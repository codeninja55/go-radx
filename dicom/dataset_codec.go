package dicom

import (
	"bytes"
	"encoding/binary"
	"io"
	"slices"
)

// readDataSet reads elements in ts's encoding until a clean EOF at a top-level tag
// boundary. EOF inside any element header or value is a truncation, surfaced as
// io.ErrUnexpectedEOF, never a graceful end (Codex DCM-003). The element loop is
// the extension point Increment 3 hooks structured SQ parsing into.
//
// The active Specific Character Set flows through the parse, not a global (PRD §9.4):
// it starts from cfg.defaultCharSet and is replaced when (0008,0005) is read, so the
// low-tagged charset element governs the customisable text VRs that follow it.
//
// The active Specific Character Set lives in cfg (a value type) and is swapped in
// place when (0008,0005) is read, so the low-tagged charset element governs the
// customisable text VRs that follow it without a global (PRD §9.4; Codex DCM-011).
func readDataSet(br *boundedReader, ts TransferSyntax, cfg readConfig) (*DataSet, error) {
	if cfg.activeCharset == nil {
		cs, err := NewSpecificCharacterSet(cfg.defaultCharSet...)
		if err != nil {
			return nil, err
		}
		cfg.activeCharset = cs
	}

	ds := NewDataSet()
	for {
		h, err := readElementHeader(br, ts)
		if err != nil {
			if isEOF(err) {
				return ds, nil // clean boundary: the dataset is complete
			}
			return nil, err
		}

		if cfg.stopAtPixelData && h.tag == TagPixelData {
			return ds, nil
		}

		var v Value
		if h.tag == TagPixelData && h.length == undefinedLength && ts.IsEncapsulated() {
			// Encapsulated pixel data: retain the verbatim fragment stream on the
			// dataset, byte-for-byte and undecoded, so metadata of a compressed file is
			// reachable and a round-trip re-emits an identical pixel stream. Decoding
			// stays in the PixelData/Frames pipeline (Codex DCM-006). Under
			// WithDeferredValues only the stream's validated byte window is recorded;
			// the delimited length is unknown until scanned, so the threshold does not
			// apply (see the option's doc).
			if cfg.deferralEnabled() {
				dv, err := deferEncapsulatedValue(br, ts, cfg)
				if err != nil {
					return nil, err
				}
				v = dv
			} else {
				stream, err := readEncapsulatedValue(br, ts)
				if err != nil {
					return nil, err
				}
				v = &encapsulatedValue{stream: stream}
			}
		} else if h.vr == VRSQ || h.length == undefinedLength {
			// An SQ (by VR) or any other undefined-length value is a sequence delimited
			// by a Sequence Delimitation Item, parsed structurally into nested datasets
			// so it is never dropped (Codex DCM-005).
			seq, err := decodeSequenceElement(br, h, ts, cfg, 1)
			if err != nil {
				return nil, err
			}
			v = &sequenceValue{seq: seq}
			h.vr = VRSQ
		} else if cfg.shouldDefer(h) {
			dv, err := deferElementValue(br, h, ts, cfg)
			if err != nil {
				return nil, err
			}
			v = dv
		} else {
			v, err = decodeValue(br, h, encodingFor(ts), cfg.activeCharset)
			if err != nil {
				return nil, err
			}
		}
		if !ds.setAppending(Element{Tag: h.tag, VR: h.vr, Value: v}) {
			cfg.recordTagOrderViolation(h.tag)
		}

		if h.tag == TagSpecificCharacterSet {
			cs, err := charsetFromElement(v)
			if err != nil {
				return nil, err
			}
			cfg.activeCharset = cs
		}
	}
}

// charsetFromElement resolves a freshly read (0008,0005) value into the active
// character set. The element is a default-repertoire CS, so its values are the
// defined terms verbatim.
func charsetFromElement(v Value) (*SpecificCharacterSet, error) {
	sv, ok := v.(*Strings)
	if !ok {
		return NewSpecificCharacterSet()
	}
	return NewSpecificCharacterSet(sv.Strings()...)
}

// writeDataSet writes ds's elements in ascending tag order in ts's encoding. Each
// element is header-then-value with the value length taken from the encoder so a
// padded character field is counted correctly.
func writeDataSet(w io.Writer, ds *DataSet, ts TransferSyntax) error {
	enc := encodingFor(ts)
	// Pixel Representation (0028,0103) disambiguates the "US or SS" placeholder on an
	// explicit-VR write (PS3.5 §8.1.1). Each dataset, including a nested SQ item, reads
	// its own value; absent the element the standard's default is unsigned.
	pr, _ := ds.GetInt(TagPixelRepresentation)
	signed := pr == 1
	// plan is the Group Length plan of the group being written, or nil. A Group Length
	// element is the first element of its group in tag order, so a group is planned
	// only when the walk meets one; a data set without one pays a tag test per element.
	var plan *groupLengthPlan
	for e := range ds.All() {
		switch {
		case isRetiredGroupLength(e.Tag):
			p, err := planGroupLength(ds, e.Tag.Group(), ts, enc, signed)
			if err != nil {
				return err
			}
			plan = p
			e.Value = groupLengthValue(e, p.total, enc)
		case plan != nil && plan.group == e.Tag.Group():
			if encoded, ok := plan.encoded[e.Tag]; ok {
				if _, err := w.Write(encoded); err != nil {
					return err
				}
				continue
			}
			if loaded, ok := plan.loaded[e.Tag]; ok {
				e.Value = loaded
			}
		}
		if err := writeElement(w, e, ts, enc, signed); err != nil {
			return err
		}
	}
	return nil
}

// writeElement writes one element, header then value, in ts's encoding. enc is
// encodingFor(ts), resolved once per dataset by the caller. signed is the enclosing
// dataset's Pixel Representation being two's-complement.
func writeElement(w io.Writer, e Element, ts TransferSyntax, enc encoding, signed bool) error {
	if e.Value == nil {
		return &ValueError{Tag: e.Tag, VR: e.VR, Msg: "element has no value"}
	}

	if dv, ok := e.Value.(*DeferredValue); ok {
		// A still-deferred value is loaded before encoding so the emitted header
		// length always agrees with the bytes that follow it; a load failure fails
		// the write with the typed error, never a wrong length.
		loaded, err := dv.Load()
		if err != nil {
			return err
		}
		e.Value = loaded
	}

	if sv, ok := e.Value.(*sequenceValue); ok {
		return writeSequenceElement(w, e.Tag, sv.seq, ts)
	}

	if ev, ok := e.Value.(*encapsulatedValue); ok {
		return writeEncapsulatedElement(w, e, ev, ts)
	}

	n := e.Value.EncodedLen(enc.byteOrder)
	if err := writeElementHeader(w, elementHeader{tag: e.Tag, vr: e.VR, length: n}, ts, signed); err != nil {
		return err
	}
	written, err := encodeValue(w, e.Value, enc)
	if err != nil {
		return err
	}
	if written != n {
		return &ValueError{Tag: e.Tag, VR: e.VR, Msg: "encoded value length disagrees with EncodedLen"}
	}
	return nil
}

// firstStandardGroup is the lowest group whose Group Length element (gggg,0000) is
// the retired form of PS3.5 §7.2. The groups below it are not Standard Data
// Elements: the Command Set and File Meta group lengths are mandatory and their own
// writers compute them.
const firstStandardGroup = 0x0008

func isRetiredGroupLength(t Tag) bool {
	return t.IsGroupLength() && t.Group() >= firstStandardGroup
}

// groupLengthPlan holds what a write needs to emit a consistent retired Group Length
// element for one group of a data set.
type groupLengthPlan struct {
	group uint16
	// total is the encoded byte count of the other elements of the group.
	total uint64
	// encoded is the complete encoding of each sequence element in the group. A
	// sequence is encoded once here and these bytes are written, so a sequence is
	// never encoded a second time to be counted: with a Group Length element at
	// every nesting level that would double the work per level.
	encoded map[Tag][]byte
	// loaded is each deferred value in the group, loaded once for both the count
	// and the write.
	loaded map[Tag]Value
}

// planGroupLength computes the value the retired Group Length element of group must
// carry when ds is written in ts: the encoded byte count of the other elements of
// the group. PS3.5 §7.2 lets a writer keep such an element only if it is consistent
// with the encoding of the Data Set, and it goes stale as soon as a value in its
// group changes length or the transfer syntax changes. A stored value that already
// disagrees with its group is replaced with this count too, so a data set that holds
// one is not written back byte for byte. It visits the elements of that one group
// only.
func planGroupLength(ds *DataSet, group uint16, ts TransferSyntax, enc encoding, signed bool) (*groupLengthPlan, error) {
	plan := &groupLengthPlan{group: group}
	first, _ := slices.BinarySearch(ds.order, NewTag(group, 0x0000))
	for _, tag := range ds.order[first:] {
		if tag.Group() != group {
			break
		}
		if tag.IsGroupLength() {
			continue
		}
		e := ds.elems[tag]
		if dv, ok := e.Value.(*DeferredValue); ok {
			loaded, err := dv.Load()
			if err != nil {
				return nil, err
			}
			if plan.loaded == nil {
				plan.loaded = make(map[Tag]Value)
			}
			plan.loaded[tag] = loaded
			e.Value = loaded
		}
		if _, ok := e.Value.(*sequenceValue); ok {
			var buf bytes.Buffer
			if err := writeElement(&buf, e, ts, enc, signed); err != nil {
				return nil, err
			}
			if plan.encoded == nil {
				plan.encoded = make(map[Tag][]byte)
			}
			plan.encoded[tag] = buf.Bytes()
			plan.total += uint64(buf.Len()) // #nosec G115 -- a buffer length is never negative
			continue
		}
		var counter byteCounter
		if err := writeElement(&counter, e, ts, enc, signed); err != nil {
			return nil, err
		}
		plan.total += counter.n
	}
	if plan.total > uint64(maxValueFieldLen) {
		return nil, &ValueError{Tag: NewTag(group, 0x0000), VR: VRUL, Msg: "group exceeds the 32-bit group length"}
	}
	return plan, nil
}

// groupLengthValue returns the Group Length value for n bytes in the form e was read
// in: a single UL value, or the four bytes an unknown VR holds. A deferred value is
// loaded first so it is recomputed like any other. A value in any other form (another
// VR, another length, a deferred value that cannot be loaded) is not a Group Length
// this writer understands and is returned unchanged.
func groupLengthValue(e Element, n uint64, enc encoding) Value {
	value, ok := materialise(e.Value)
	if !ok {
		return e.Value
	}
	switch v := value.(type) {
	case *Ints:
		if v.vr == VRUL && len(v.vals) == 1 {
			return NewInts(VRUL, int64(n)) // #nosec G115 -- planGroupLength bounds n to the 32-bit length
		}
	case *Bytes:
		if len(v.b) == 4 {
			bo := enc.byteOrder
			if v.vr == VRUN {
				// The value field of UN is not byte-swapped: it stays in the little-endian
				// order of the encoding it came from (PS3.5 §6.2.2). Under Implicit VR
				// every Group Length is read as UN, since the dictionary has none.
				bo = binary.LittleEndian
			}
			b := make([]byte, 4)
			bo.PutUint32(b, uint32(n)) // #nosec G115 -- planGroupLength bounds n to the 32-bit length
			return newBytesOwned(v.vr, b)
		}
	}
	return e.Value
}

// byteCounter is an io.Writer that only counts the bytes written to it.
type byteCounter struct{ n uint64 }

func (c *byteCounter) Write(p []byte) (int, error) {
	c.n += uint64(len(p))
	return len(p), nil
}

// writeEncapsulatedElement writes an encapsulated (7FE0,0010) element: the
// undefined-length header followed by the verbatim fragment stream, which already
// ends with its Sequence Delimitation Item. Only an encapsulated transfer syntax
// may carry it — under an uncompressed syntax pixel data must be native (PS3.5
// A.4) — so a dataset still holding fragments fails closed rather than emitting a
// non-conformant stream; re-encode it first (Transcode + File.SetPixelData).
func writeEncapsulatedElement(w io.Writer, e Element, ev *encapsulatedValue, ts TransferSyntax) error {
	if !ts.IsEncapsulated() {
		return &ValueError{
			Tag: e.Tag, VR: e.VR,
			Msg: "encapsulated pixel data cannot be written under an uncompressed transfer syntax; transcode it first",
		}
	}
	// Encapsulated pixel data carries a concrete VR (OB/OW), so the US-or-SS
	// disambiguation does not apply: signed is false.
	if err := writeElementHeader(w, elementHeader{tag: e.Tag, vr: e.VR, length: undefinedLength}, ts, false); err != nil {
		return err
	}
	_, err := w.Write(ev.stream)
	return err
}

// writeSequenceElement writes an SQ element: its header with the recorded length
// form (the 0xFFFFFFFF sentinel for an undefined-length sequence, the exact item
// byte count otherwise) followed by the structured item body. The length form is the
// one the sequence was read with, so a sequence-bearing dataset round-trips
// byte-identically (PS3.5 §7.5; Codex DCM-005).
func writeSequenceElement(w io.Writer, tag Tag, seq *Sequence, ts TransferSyntax) error {
	headerLen := undefinedLength
	if !seq.undefinedLength {
		n, err := sequenceEncodedLen(seq, ts)
		if err != nil {
			return err
		}
		headerLen = n
	}
	// A sequence read from a VR UN element is written back under VR UN: its items stay
	// Implicit VR Little Endian (PS3.5 §6.2.2), which an SQ header would misdescribe.
	vr := VRSQ
	if seq.unknownVR {
		vr = VRUN
	}
	// An SQ header carries the concrete VRSQ, so the US-or-SS disambiguation does not
	// apply: signed is false.
	if err := writeElementHeader(w, elementHeader{tag: tag, vr: vr, length: headerLen}, ts, false); err != nil {
		return err
	}
	_, err := encodeSequenceValue(w, seq, ts)
	return err
}
