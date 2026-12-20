package dicom

// File is a parsed Part 10 object: the 128-byte preamble, the File Meta
// Information group, and the main dataset encoded in the transfer syntax named by
// (0002,0010).
type File struct {
	Preamble [128]byte
	Meta     *FileMeta
	DataSet  *DataSet
}

// FileMeta is the group-0002 File Meta Information, always encoded Explicit VR
// Little Endian. The required elements are surfaced as typed fields; Elements
// holds the full group-0002 dataset including any optional elements. Keep
// Elements to preserve nonstandard space padding on unchanged UIDs.
type FileMeta struct {
	MediaStorageSOPClassUID    SOPClassUID
	MediaStorageSOPInstanceUID SOPInstanceUID
	TransferSyntaxUID          TransferSyntax
	ImplementationClassUID     UID
	Elements                   *DataSet
}

// readConfig holds the resolved read options. There is no global mutable config;
// every knob is a functional option (PRD §9.4).
type readConfig struct {
	maxElementLen    uint32
	maxInflatedBytes int64
	maxSequenceDepth int
	stopAtPixelData  bool
	fileMeta         bool // allow a single legacy UI space pad only inside Part 10 File Meta
	// lenientDates relaxes DA parsing to accept the legacy YYYY and YYYYMM partial
	// forms. Strict YYYYMMDD is the default (Codex DCM-010). It sits beside the other
	// bool so the struct does not grow past its 96-byte allocation size class.
	lenientDates bool
	// defaultCharSet is the fallback Specific Character Set defined terms applied to
	// customisable text VRs when the dataset has no (0008,0005). Empty means the
	// default repertoire (ISO 646).
	defaultCharSet []string
	// activeCharset is the resolved Specific Character Set in force at the current
	// parse position. It flows through readConfig copies (a value type), so each
	// dataset and sequence-item scope can swap its own pointer without a global or a
	// shared mutation (PRD §9.4). nil means the default repertoire.
	activeCharset *SpecificCharacterSet
	// deferThreshold is the value-field size in bytes above which an element is
	// recorded as a *DeferredValue instead of materialised. Negative means deferral
	// is off (the default). deferPath is the re-openable source each deferred value
	// loads from; only ReadFile can supply it, so Read and DecodeDataSet reject the
	// option fail-closed.
	deferThreshold int64
	deferPath      string
	// tagOrder receives the tags WithTagOrderViolations reports; nil records nothing.
	// It is shared by every readConfig copy of one read.
	tagOrder *tagOrderReport
}

// maxTagOrderViolations caps how many tags one read records through
// WithTagOrderViolations, so a part that repeats one tag many times cannot grow the
// caller's slice without bound.
const maxTagOrderViolations = 64

// fileMetaGroup is the group of every File Meta Information element (PS3.10 §7.1).
const fileMetaGroup uint16 = 0x0002

// tagOrderReport is the caller's slice and the length at which this read stops
// appending to it.
type tagOrderReport struct {
	dst   *[]Tag
	limit int
}

// recordTagOrderViolation appends t to the caller's slice, if any, up to the cap.
func (c *readConfig) recordTagOrderViolation(t Tag) {
	if c.tagOrder != nil && len(*c.tagOrder.dst) < c.tagOrder.limit {
		*c.tagOrder.dst = append(*c.tagOrder.dst, t)
	}
}

// recordMainDataSetFileMetaElements reports each group 0002 element in the parsed main
// data set, which a parser may take for File Meta. The raw check after the File Meta
// group does not see one under a deflated transfer syntax, where the bytes are a
// deflate stream, or under Explicit VR Big Endian, where group 0002 is the bytes 00 02.
// The walk stops at the first element past group 0002.
func (c *readConfig) recordMainDataSetFileMetaElements(ds *DataSet) {
	if c.tagOrder == nil {
		return
	}
	for _, t := range ds.order {
		if t.Group() > fileMetaGroup {
			return
		}
		if t.Group() == fileMetaGroup {
			c.recordTagOrderViolation(t)
		}
	}
}

// recordFileMetaGroupViolations reports the elements of the parsed File Meta group that
// would move its end for a parser that reads group 0002 until the group changes, or
// keeps the last (0002,0000), instead of trusting the first (0002,0000) as this reader
// does: an element of another group, and a second (0002,0000).
func (c *readConfig) recordFileMetaGroupViolations(group *DataSet) {
	if c.tagOrder == nil {
		return
	}
	for _, t := range group.order {
		if t.Group() != fileMetaGroup || t == tagFileMetaGroupLength {
			c.recordTagOrderViolation(t)
		}
	}
}

// deferralEnabled reports whether this read records deferred values.
func (c *readConfig) deferralEnabled() bool { return c.deferThreshold >= 0 }

// shouldDefer reports whether h's value is recorded as deferred rather than
// materialised: deferral is on, the length is defined and over the threshold, the
// element is not a sequence, and it is not (0008,0005) — the active character set
// always materialises because it governs the decode of the text elements that
// follow it.
func (c *readConfig) shouldDefer(h elementHeader) bool {
	return c.deferralEnabled() &&
		h.vr != VRSQ &&
		h.length != undefinedLength &&
		int64(h.length) > c.deferThreshold &&
		h.tag != TagSpecificCharacterSet
}

// ReadOption configures a Read/ReadFile call.
type ReadOption func(*readConfig)

// defaultMaxSequenceDepth bounds SQ nesting unless the caller overrides it. It
// guards against a maliciously deep sequence (Increment 3 enforces it).
const defaultMaxSequenceDepth = 64

// defaultMaxInflatedBytes caps the total bytes inflated from a Deflated Explicit VR
// LE main dataset when the caller does not override it with WithMaxInflatedBytes. A
// DEFLATE stream lets a tiny input expand into a long run of small valid elements,
// so without a total bound the deflated read path can be driven to spin (a
// decompression bomb). The budget is generous: DICOM deflate ratios are modest (the
// metadata is mostly short text and small binary fields, well under an order of
// magnitude), so 4 GiB comfortably holds a legitimate deflated study's inflated main
// dataset — far larger than the 256 MiB per-element cap that bounds any single value
// — while still being finite, so a hostile stream fails fast instead of running
// without end.
const defaultMaxInflatedBytes int64 = 4 << 30 // 4 GiB

// newReadConfig resolves opts over the safe defaults.
func newReadConfig(opts ...ReadOption) readConfig {
	cfg := readConfig{
		maxElementLen:    defaultMaxElementLen,
		maxInflatedBytes: defaultMaxInflatedBytes,
		maxSequenceDepth: defaultMaxSequenceDepth,
		deferThreshold:   -1,
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	return cfg
}

// WithMaxElementLen caps a single element's value field. A length over n is
// rejected before allocation (Codex DCM-004).
func WithMaxElementLen(n uint32) ReadOption {
	return func(c *readConfig) { c.maxElementLen = n }
}

// WithMaxInflatedBytes caps the total bytes inflated from a Deflated Explicit VR LE
// main dataset (default 4 GiB). A stream that inflates past n is rejected with a
// *LimitExceededError rather than allowed to spin the element loop, which is how a
// tiny crafted DEFLATE stream would otherwise mount a decompression-bomb denial of
// service. A non-positive n disables the bound. It has no effect on the four
// uncompressed transfer syntaxes, which carry no DEFLATE stream.
func WithMaxInflatedBytes(n int64) ReadOption {
	return func(c *readConfig) { c.maxInflatedBytes = n }
}

// WithMaxSequenceDepth caps SQ nesting (default 64).
func WithMaxSequenceDepth(n int) ReadOption {
	return func(c *readConfig) { c.maxSequenceDepth = n }
}

// WithStopAtPixelData defers the pixel-data element for a partial read.
func WithStopAtPixelData() ReadOption {
	return func(c *readConfig) { c.stopAtPixelData = true }
}

// WithDeferredValues defers element values larger than threshold bytes (pydicom's
// defer_size analogue, PRD §6.2): instead of materialising the value, the reader
// records its byte window as a *DeferredValue and skips it, so memory stays bounded
// while reading large objects. The value is loaded from the source file on first
// access — transparently through the dataset accessors and the write path, or
// explicitly through (*DeferredValue).Load when the load error matters. A threshold
// of 0 defers every non-empty value; a negative threshold disables deferral.
//
// Deferral requires a re-openable source, so it works only with ReadFile: Read and
// DecodeDataSet reject the option fail-closed because a generic io.Reader cannot be
// re-read on demand. Deflated Explicit VR LE is also rejected fail-closed: element
// offsets there address the inflated stream, which is not seekable in the source
// file. Under an encapsulated transfer syntax the (7FE0,0010) fragment stream is
// always deferred (its delimited length is unknown until it has been scanned); the
// scan still validates the item structure byte for byte. (0008,0005) Specific
// Character Set is never deferred — it governs the decode of the elements that
// follow it.
//
// The source file must still be present and unmodified when a deferred value loads;
// the recorded window is re-validated against the file on every load and a source
// that shrank or stopped parsing is a typed *DeferredLoadError, never a panic.
func WithDeferredValues(threshold int64) ReadOption {
	return func(c *readConfig) { c.deferThreshold = threshold }
}

// WithLenientDates accepts the legacy partial DA forms (YYYY and YYYYMM) in
// addition to the strict YYYYMMDD. Strict parsing is the default: the prototype
// accepted partial dates unconditionally, silently treating them as valid clinical
// metadata (Codex DCM-010).
func WithLenientDates() ReadOption {
	return func(c *readConfig) { c.lenientDates = true }
}

// WithDefaultCharacterSet sets the Specific Character Set defined terms applied to
// customisable text VRs when the dataset itself carries no (0008,0005). A dataset's
// own (0008,0005) always takes precedence (PS3.5 §6.1.2.3). With no terms the default
// repertoire (ISO 646) is used.
func WithDefaultCharacterSet(cs ...string) ReadOption {
	return func(c *readConfig) { c.defaultCharSet = append([]string(nil), cs...) }
}

// WithTagOrderViolations appends to *dst the tag of each element whose tag is not
// greater than every tag read before it in the same data set: a repeated tag or a tag
// out of ascending order, which PS3.5 §7.1 does not allow. It covers the File Meta group
// and the top-level data set, where the transfer syntax and the SOP and study identity
// live; elements inside sequence items are not checked. It also reports what would move
// the end of the File Meta group for a parser that does not trust the first (0002,0000)
// Group Length: an element of another group inside the declared group, a second
// (0002,0000), raw bytes after the declared group that start 02 00 (checked before any
// inflate and reported as the group 0002 tag a Little Endian parser would read there),
// and a group 0002 element in the parsed main data set. One element can match both of
// the last two and then appears twice.
// At most 64 tags are recorded per read, in addition to what *dst already holds.
//
// The read itself is unchanged: such a file is accepted, and for a repeated tag the
// data set keeps the last value read. A caller that hands the original bytes onward
// can use the report to refuse an object that a reader keeping the first value would
// see differently. Only tags are recorded, never values.
func WithTagOrderViolations(dst *[]Tag) ReadOption {
	return func(c *readConfig) {
		if dst != nil {
			c.tagOrder = &tagOrderReport{dst: dst, limit: len(*dst) + maxTagOrderViolations}
		}
	}
}

// writeConfig holds the resolved write options.
type writeConfig struct{}

// WriteOption configures a Write/WriteFile call.
type WriteOption func(*writeConfig)

// newWriteConfig resolves opts over the defaults.
func newWriteConfig(opts ...WriteOption) writeConfig {
	var cfg writeConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	return cfg
}
