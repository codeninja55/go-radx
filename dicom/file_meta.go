package dicom

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

// fileMetaTransferSyntax is the fixed encoding of the File Meta Information group:
// it is always Explicit VR Little Endian regardless of the main dataset's syntax
// (PS3.10 §7.1).
const fileMetaTransferSyntax = ExplicitVRLittleEndian

// dicmMagic is the 4-byte prefix following the 128-byte preamble.
const dicmMagic = "DICM"

// File Meta required-element tags.
var (
	tagFileMetaGroupLength   = NewTag(0x0002, 0x0000)
	tagMediaStorageSOPClass  = NewTag(0x0002, 0x0002)
	tagMediaStorageSOPInst   = NewTag(0x0002, 0x0003)
	tagTransferSyntax        = NewTag(0x0002, 0x0010)
	tagImplementationClassID = NewTag(0x0002, 0x0012)
)

// readPreamble reads the 128-byte preamble and validates the DICM magic. A stream
// missing the magic is not a Part 10 file.
func readPreamble(br *boundedReader) ([]byte, error) {
	preamble, err := br.readExact(128)
	if err != nil {
		return nil, midElementEOF(err)
	}
	magic, err := br.readExact(4)
	if err != nil {
		return nil, midElementEOF(err)
	}
	if string(magic) != dicmMagic {
		return nil, fmt.Errorf("dicom: not a Part 10 file: missing %q magic after preamble", dicmMagic)
	}
	return preamble, nil
}

// readFileMeta reads the File Meta Information group. (0002,0000) Group Length is
// required (Type 1) and read first; it bounds the group exactly, so the reader
// consumes precisely the declared bytes and stops at the boundary before the main
// dataset (PS3.10 Table 7.1-1).
func readFileMeta(br *boundedReader, tagOrder *tagOrderReport) (*FileMeta, error) {
	h, err := readElementHeader(br, fileMetaTransferSyntax)
	if err != nil {
		return nil, midElementEOF(err)
	}
	if h.tag != tagFileMetaGroupLength {
		return nil, fmt.Errorf("dicom: file meta must start with %s File Meta Information Group Length, got %s",
			tagFileMetaGroupLength, h.tag)
	}
	glVal, err := decodeValue(br, h, encodingFor(fileMetaTransferSyntax), nil)
	if err != nil {
		return nil, err
	}
	ints, ok := glVal.(*Ints)
	if !ok || len(ints.Ints()) != 1 {
		return nil, fmt.Errorf("dicom: %s File Meta Information Group Length is not a single UL value", tagFileMetaGroupLength)
	}
	groupLen := ints.Ints()[0]
	// The group length is a UL (0..2^32-1); GetInt-style decoding can surface a
	// wider hostile VR, so an out-of-range value is rejected rather than truncated
	// into a wrong parse boundary.
	if groupLen < 0 || groupLen > int64(math.MaxUint32) {
		return nil, fmt.Errorf("dicom: file meta group length %d outside the UL range", groupLen)
	}

	// Read exactly groupLen bytes; that hard boundary is what keeps file-meta
	// parsing from spilling into the main dataset, and a short read here is a
	// truncated file (Codex DCM-003).
	groupBytes, err := br.readN(uint32(groupLen)) // #nosec G115 -- bounded by the UL range check above
	if err != nil {
		return nil, err
	}

	inner := newBoundedReader(bytes.NewReader(groupBytes), defaultMaxElementLen)
	metaCfg := newReadConfig()
	metaCfg.fileMeta = true
	metaCfg.tagOrder = tagOrder
	elems, err := readDataSet(inner, fileMetaTransferSyntax, metaCfg)
	if err != nil {
		return nil, err
	}
	if rem, _ := inner.remaining(); rem != 0 {
		return nil, fmt.Errorf("dicom: file meta group length does not align with its elements: %d trailing bytes", rem)
	}
	metaCfg.recordFileMetaGroupViolations(elems)

	return fileMetaFromDataSet(elems)
}

// Some senders use SPACE instead of NUL to make an odd-length UI even.
// Check the actual wire bytes before ordinary UI decoding strips a NUL.
func decodeFileMetaUID(br *boundedReader, length uint32) (Value, error) {
	raw, err := br.readN(length)
	if err != nil {
		return nil, err
	}
	if len(raw) > 0 && len(raw)%2 == 0 && raw[len(raw)-1] == ' ' {
		if uid, err := ParseUID(string(raw[:len(raw)-1])); err == nil {
			return newStringsRaw(VRUI, raw, string(uid)), nil
		}
	}
	return decodeStrings(VRUI, raw, nil)
}

// fileMetaFromDataSet projects the typed required fields out of the parsed
// group-0002 dataset, keeping the full dataset for optional elements.
func fileMetaFromDataSet(elems *DataSet) (*FileMeta, error) {
	meta := &FileMeta{Elements: elems}
	if v, ok := elems.GetString(tagMediaStorageSOPClass); ok {
		meta.MediaStorageSOPClassUID = SOPClassUID(v)
	}
	if v, ok := elems.GetString(tagMediaStorageSOPInst); ok {
		meta.MediaStorageSOPInstanceUID = SOPInstanceUID(v)
	}
	if v, ok := elems.GetString(tagTransferSyntax); ok {
		meta.TransferSyntaxUID = TransferSyntax(v)
	}
	if v, ok := elems.GetString(tagImplementationClassID); ok {
		meta.ImplementationClassUID = UID(v)
	}
	if meta.TransferSyntaxUID == "" {
		return nil, fmt.Errorf("dicom: file meta is missing %s Transfer Syntax UID", tagTransferSyntax)
	}
	return meta, nil
}

// recordFileMetaContinuation looks at the bytes after the declared File Meta group as a
// parser that reads group 0002 until the group changes sees them: raw, before any
// inflate, and as Little Endian File Meta whatever the transfer syntax. If they start
// 02 00 that parser reads another group 0002 element there, so its tag is reported. The
// bytes read are put back in front of br, so the parse that follows is unchanged.
func (c *readConfig) recordFileMetaContinuation(br *boundedReader) error {
	head := make([]byte, 4)
	n, err := io.ReadFull(br.r, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	head = head[:n]
	if n >= 2 && head[0] == 0x02 && head[1] == 0x00 {
		var element uint16
		if n == 4 {
			element = binary.LittleEndian.Uint16(head[2:4])
		}
		c.recordTagOrderViolation(NewTag(fileMetaGroup, element))
	}
	pr := &prefixReader{prefix: head, r: br.r}
	br.r = pr
	if br.ln != nil {
		br.ln = prefixLen{pr: pr, ln: br.ln}
	}
	return nil
}

// prefixReader returns prefix and then reads from r. It has no Len method on purpose:
// a reader with no knowable length must not satisfy lener, or newBoundedReader would
// trust a length it cannot report.
type prefixReader struct {
	prefix []byte
	r      io.Reader
}

func (p *prefixReader) Read(b []byte) (int, error) {
	if len(p.prefix) > 0 {
		n := copy(b, p.prefix)
		p.prefix = p.prefix[n:]
		return n, nil
	}
	return p.r.Read(b)
}

// prefixLen is the remaining length of a prefixReader whose source length is knowable:
// the unread prefix plus what the source still holds.
type prefixLen struct {
	pr *prefixReader
	ln lener
}

func (p prefixLen) Len() int { return len(p.pr.prefix) + p.ln.Len() }
