package dicom

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

// The helpers below assemble element bytes by hand, so an input never comes from the
// writer under test.

const unSeqUndefined = 0xFFFFFFFF

func unSeqHeader(bo binary.ByteOrder, group, element uint16) []byte {
	b := make([]byte, 4)
	bo.PutUint16(b[0:2], group)
	bo.PutUint16(b[2:4], element)
	return b
}

func unSeqLen32(bo binary.ByteOrder, n uint32) []byte {
	b := make([]byte, 4)
	bo.PutUint32(b, n)
	return b
}

// unSeqImplicit encodes one Implicit VR Little Endian element.
func unSeqImplicit(group, element uint16, value []byte) []byte {
	bo := binary.LittleEndian
	return slices.Concat(unSeqHeader(bo, group, element), unSeqLen32(bo, uint32(len(value))), value)
}

// unSeqExplicitLong encodes an explicit-VR element header in the long form (2-byte
// reserved field, 4-byte length) followed by value. length is written as given.
func unSeqExplicitLong(bo binary.ByteOrder, group, element uint16, vr string, length uint32, value []byte) []byte {
	return slices.Concat(unSeqHeader(bo, group, element), []byte(vr), []byte{0, 0}, unSeqLen32(bo, length), value)
}

// unSeqExplicitShort encodes an explicit-VR element header in the short form (2-byte length).
func unSeqExplicitShort(bo binary.ByteOrder, group, element uint16, vr string, value []byte) []byte {
	n := make([]byte, 2)
	bo.PutUint16(n, uint16(len(value)))
	return slices.Concat(unSeqHeader(bo, group, element), []byte(vr), n, value)
}

// unSeqBody is the value field of an undefined-length sequence in Implicit VR Little
// Endian: one undefined-length item holding a Referenced SOP Instance UID and a
// private element, then the Sequence Delimitation Item.
func unSeqBody(referencedUID string) []byte {
	bo := binary.LittleEndian
	item := slices.Concat(
		unSeqImplicit(0x0008, 0x1155, []byte(referencedUID)),
		unSeqImplicit(0x0029, 0x1002, []byte{1, 2, 3, 4}),
	)
	return slices.Concat(
		unSeqHeader(bo, 0xFFFE, 0xE000), unSeqLen32(bo, unSeqUndefined), item,
		unSeqHeader(bo, 0xFFFE, 0xE00D), unSeqLen32(bo, 0),
		unSeqHeader(bo, 0xFFFE, 0xE0DD), unSeqLen32(bo, 0),
	)
}

const unSeqReferencedUID = "1.2.826.0.1.3680043.8.498.100000004" + "\x00"

func referencedUIDInside(t *testing.T, ds *DataSet, sequence Tag) string {
	t.Helper()
	seq, ok := ds.GetSequence(sequence)
	if !ok {
		t.Fatalf("%s is not a sequence", sequence)
	}
	for it := range seq.Items() {
		uid, _ := it.DataSet.GetString(NewTag(0x0008, 0x1155))
		return uid
	}
	t.Fatalf("%s has no items", sequence)
	return ""
}

// PS3.5 6.2.2: the value field of a VR UN element with undefined length is encoded
// with Implicit VR Little Endian, whatever the transfer syntax of the data set.
func TestUNUndefinedLengthIsImplicitVRSequence(t *testing.T) {
	private := NewTag(0x0029, 0x1010)
	want := "1.2.826.0.1.3680043.8.498.100000004"

	cases := []struct {
		name string
		ts   TransferSyntax
		bo   binary.ByteOrder
	}{
		{"Explicit VR Little Endian", ExplicitVRLittleEndian, binary.LittleEndian},
		{"Explicit VR Big Endian", ExplicitVRBigEndian, binary.BigEndian},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := slices.Concat(
				unSeqExplicitShort(tc.bo, 0x0029, 0x0010, "LO", []byte("ACME SYNTHETIC")),
				unSeqExplicitLong(tc.bo, 0x0029, 0x1010, "UN", unSeqUndefined, unSeqBody(unSeqReferencedUID)),
				unSeqExplicitShort(tc.bo, 0x0032, 0x1060, "LO", []byte("AFTER ")),
			)
			ds, err := DecodeDataSet(bytes.NewReader(in), tc.ts)
			if err != nil {
				t.Fatalf("DecodeDataSet: %v", err)
			}
			if got := referencedUIDInside(t, ds, private); got != want {
				t.Errorf("UID inside the UN sequence = %q, want %q", got, want)
			}
			if got, _ := ds.GetString(NewTag(0x0032, 0x1060)); got != "AFTER" {
				t.Errorf("element after the UN sequence = %q, want %q", got, "AFTER")
			}

			var out bytes.Buffer
			if err := EncodeDataSet(&out, ds, tc.ts); err != nil {
				t.Fatalf("EncodeDataSet: %v", err)
			}
			if !bytes.Equal(out.Bytes(), in) {
				t.Errorf("round trip is not byte-identical\n in: % x\nout: % x", in, out.Bytes())
			}
		})
	}
}

// The same element inside an item of a defined-length explicit-VR sequence: the
// enclosing item and sequence lengths must count the UN sequence as it is written.
func TestUNUndefinedLengthInsideDefinedLengthItem(t *testing.T) {
	bo := binary.LittleEndian
	private := NewTag(0x0029, 0x1010)

	itemBody := slices.Concat(
		unSeqExplicitShort(bo, 0x0008, 0x1150, "UI", []byte("1.2.840.10008.5.1.4.1.1.2\x00")),
		unSeqExplicitLong(bo, 0x0029, 0x1010, "UN", unSeqUndefined, unSeqBody(unSeqReferencedUID)),
	)
	item := slices.Concat(unSeqHeader(bo, 0xFFFE, 0xE000), unSeqLen32(bo, uint32(len(itemBody))), itemBody)
	in := unSeqExplicitLong(bo, 0x0008, 0x1140, "SQ", uint32(len(item)), item)

	ds, err := DecodeDataSet(bytes.NewReader(in), ExplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("DecodeDataSet: %v", err)
	}
	outer, ok := ds.GetSequence(NewTag(0x0008, 0x1140))
	if !ok || outer.Len() != 1 {
		t.Fatalf("enclosing sequence was not read as one item")
	}
	for it := range outer.Items() {
		if got := referencedUIDInside(t, it.DataSet, private); got != "1.2.826.0.1.3680043.8.498.100000004" {
			t.Errorf("UID inside the nested UN sequence = %q", got)
		}
	}

	var out bytes.Buffer
	if err := EncodeDataSet(&out, ds, ExplicitVRLittleEndian); err != nil {
		t.Fatalf("EncodeDataSet: %v", err)
	}
	if !bytes.Equal(out.Bytes(), in) {
		t.Errorf("round trip is not byte-identical\n in: % x\nout: % x", in, out.Bytes())
	}
}

// A non-conformant writer can put explicit-VR items inside a UN element of undefined
// length. The reader parses the value field as Implicit VR Little Endian as PS3.5
// 6.2.2 requires and does not guess another encoding. When that parse fails, the
// error is a *ValueError that names the UN element and the encoding used, still
// reaches the underlying cause, and carries no value.
func TestUNUndefinedLengthWithExplicitVRItemsNamesElement(t *testing.T) {
	bo := binary.LittleEndian
	private := NewTag(0x0029, 0x1010)
	uid := "1.2.826.0.1.3680043.8.498.100000004\x00"

	explicitItem := slices.Concat(
		unSeqExplicitShort(bo, 0x0008, 0x1155, "UI", []byte(uid)),
		unSeqExplicitShort(bo, 0x0029, 0x1002, "LO", []byte("ABCD")),
	)
	body := slices.Concat(
		unSeqHeader(bo, 0xFFFE, 0xE000), unSeqLen32(bo, unSeqUndefined), explicitItem,
		unSeqHeader(bo, 0xFFFE, 0xE00D), unSeqLen32(bo, 0),
		unSeqHeader(bo, 0xFFFE, 0xE0DD), unSeqLen32(bo, 0),
	)
	main := slices.Concat(
		unSeqExplicitShort(bo, 0x0029, 0x0010, "LO", []byte("ACME SYNTHETIC")),
		unSeqExplicitLong(bo, 0x0029, 0x1010, "UN", unSeqUndefined, body),
		unSeqExplicitShort(bo, 0x0032, 0x1060, "LO", []byte("AFTER ")),
	)

	// Read as Implicit VR, the "UI" bytes and the 2-byte length of the first item
	// element become a 4-byte length of about 2.4 MB. How that misread fails depends
	// on the source and the limits, and every way must give the same typed error.
	cases := []struct {
		name  string
		read  func() error
		cause func(error) bool
	}{
		{
			name: "data set from a source of known length",
			read: func() error {
				_, err := DecodeDataSet(bytes.NewReader(main), ExplicitVRLittleEndian)
				return err
			},
			cause: func(err error) bool { return errors.Is(err, io.ErrUnexpectedEOF) },
		},
		{
			name: "Part 10 file from a source of unknown length",
			read: func() error {
				stream := part10WithRawMain(t, main)
				_, err := Read(struct{ io.Reader }{bytes.NewReader(stream)})
				return err
			},
			cause: func(err error) bool { return errors.Is(err, io.ErrUnexpectedEOF) },
		},
		{
			name: "element length cap below the misread length",
			read: func() error {
				_, err := DecodeDataSet(bytes.NewReader(main), ExplicitVRLittleEndian, WithMaxElementLen(1024))
				return err
			},
			cause: func(err error) bool {
				_, ok := errors.AsType[*LimitExceededError](err)
				return ok
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.read()
			if err == nil {
				t.Fatal("read accepted explicit-VR items inside a UN element of undefined length")
			}
			ve, ok := errors.AsType[*ValueError](err)
			if !ok {
				t.Fatalf("error = %v (%T), want a *ValueError", err, err)
			}
			if ve.Tag != private || ve.VR != VRUN {
				t.Errorf("error names %s %s, want %s UN", ve.Tag, ve.VR, private)
			}
			msg := err.Error()
			for _, want := range []string{"Implicit VR Little Endian", "PS3.5 Section 6.2.2"} {
				if !strings.Contains(msg, want) {
					t.Errorf("error %q does not say %q", msg, want)
				}
			}
			if errors.Unwrap(ve) == nil {
				t.Errorf("error does not wrap its cause: %v", err)
			}
			if !tc.cause(err) {
				t.Errorf("error does not reach the expected underlying cause: %v", err)
			}
			for _, value := range []string{"1.2.826", "ACME", "AFTER"} {
				if strings.Contains(msg, value) {
					t.Errorf("error %q carries value text %q", msg, value)
				}
			}
		})
	}
}

func TestCloneKeepsUNSequenceEncoding(t *testing.T) {
	bo := binary.LittleEndian
	in := unSeqExplicitLong(bo, 0x0029, 0x1010, "UN", unSeqUndefined, unSeqBody(unSeqReferencedUID))
	ds, err := DecodeDataSet(bytes.NewReader(in), ExplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("DecodeDataSet: %v", err)
	}
	var out bytes.Buffer
	if err := EncodeDataSet(&out, ds.Clone(), ExplicitVRLittleEndian); err != nil {
		t.Fatalf("EncodeDataSet: %v", err)
	}
	if !bytes.Equal(out.Bytes(), in) {
		t.Errorf("a clone does not re-encode byte-identically\n in: % x\nout: % x", in, out.Bytes())
	}
}
