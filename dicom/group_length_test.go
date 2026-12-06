package dicom

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The helpers below assemble element bytes by hand, so an input never comes from the
// writer under test.

func groupLenExplicit(group, element uint16, vr string, value []byte) []byte {
	bo := binary.LittleEndian
	b := bo.AppendUint16(nil, group)
	b = bo.AppendUint16(b, element)
	b = append(b, vr...)
	b = bo.AppendUint16(b, uint16(len(value)))
	return append(b, value...)
}

func groupLenImplicit(group, element uint16, value []byte) []byte {
	bo := binary.LittleEndian
	b := bo.AppendUint16(nil, group)
	b = bo.AppendUint16(b, element)
	b = bo.AppendUint32(b, uint32(len(value)))
	return append(b, value...)
}

func groupLenUL(n int) []byte { return binary.LittleEndian.AppendUint32(nil, uint32(n)) }

// groupLenExplicitDataSet is a data set with a retired Group Length element
// (gggg,0000) at the head of groups 0008 and 0020. study is the Study Instance UID.
func groupLenExplicitDataSet(study string) []byte {
	group8 := slices.Concat(
		groupLenExplicit(0x0008, 0x0016, "UI", []byte("1.2.840.10008.5.1.4.1.1.2\x00")),
		groupLenExplicit(0x0008, 0x0018, "UI", []byte("1.2.3.4.5.6\x00")),
	)
	group20 := slices.Concat(
		groupLenExplicit(0x0020, 0x000D, "UI", []byte(study)),
		groupLenExplicit(0x0020, 0x000E, "UI", []byte("1.2.3.4.5\x00")),
	)
	return slices.Concat(
		groupLenExplicit(0x0008, 0x0000, "UL", groupLenUL(len(group8))), group8,
		groupLenExplicit(0x0020, 0x0000, "UL", groupLenUL(len(group20))), group20,
	)
}

func groupLenImplicitDataSet(study string) []byte {
	group20 := slices.Concat(
		groupLenImplicit(0x0020, 0x000D, []byte(study)),
		groupLenImplicit(0x0020, 0x000E, []byte("1.2.3.4.5\x00")),
	)
	return slices.Concat(groupLenImplicit(0x0020, 0x0000, groupLenUL(len(group20))), group20)
}

// PS3.5 7.2: Group Length elements are retired, but "if present they shall be
// consistent with the encoding of the Data Set". A data set whose Group Length values
// already match their groups, read and written without a change, keeps them byte for
// byte. A value that does not match is replaced: see
// TestStaleGroupLengthIsReplacedWithTheCorrectCount.
func TestGroupLengthRoundTripsUnchanged(t *testing.T) {
	cases := map[string]struct {
		ts TransferSyntax
		in []byte
	}{
		"Explicit VR Little Endian": {ExplicitVRLittleEndian, groupLenExplicitDataSet("1.2.3.4\x00")},
		"Implicit VR Little Endian": {ImplicitVRLittleEndian, groupLenImplicitDataSet("1.2.3.4\x00")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ds, err := DecodeDataSet(bytes.NewReader(tc.in), tc.ts)
			if err != nil {
				t.Fatalf("DecodeDataSet: %v", err)
			}
			var out bytes.Buffer
			if err := EncodeDataSet(&out, ds, tc.ts); err != nil {
				t.Fatalf("EncodeDataSet: %v", err)
			}
			if !bytes.Equal(out.Bytes(), tc.in) {
				t.Errorf("round trip is not byte-identical\n in: % x\nout: % x", tc.in, out.Bytes())
			}
		})
	}
}

// After a value in the group changes length, the Group Length element is written
// with the new byte count of the group. The expected bytes are the hand-built data
// set for the new value.
func TestGroupLengthIsRecomputedOnWrite(t *testing.T) {
	const longer = "1.2.3.4.5.6.7.8.9.10.11\x00"
	cases := map[string]struct {
		ts   TransferSyntax
		in   []byte
		want []byte
	}{
		"Explicit VR Little Endian": {
			ExplicitVRLittleEndian, groupLenExplicitDataSet("1.2.3.4\x00"), groupLenExplicitDataSet(longer),
		},
		"Implicit VR Little Endian": {
			ImplicitVRLittleEndian, groupLenImplicitDataSet("1.2.3.4\x00"), groupLenImplicitDataSet(longer),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ds, err := DecodeDataSet(bytes.NewReader(tc.in), tc.ts)
			if err != nil {
				t.Fatalf("DecodeDataSet: %v", err)
			}
			ds.Set(Element{Tag: TagStudyInstanceUID, VR: VRUI, Value: NewStrings(VRUI, "1.2.3.4.5.6.7.8.9.10.11")})

			var out bytes.Buffer
			if err := EncodeDataSet(&out, ds, tc.ts); err != nil {
				t.Fatalf("EncodeDataSet: %v", err)
			}
			if !bytes.Equal(out.Bytes(), tc.want) {
				t.Errorf("group length was not recomputed\nwant: % x\n got: % x", tc.want, out.Bytes())
			}
		})
	}
}

// A Group Length element inside a sequence item counts the elements of its group in
// that item only.
func TestGroupLengthInsideSequenceItemIsRecomputed(t *testing.T) {
	ds, err := DecodeDataSet(bytes.NewReader(groupLenExplicitDataSet("1.2.3.4\x00")), ExplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("DecodeDataSet: %v", err)
	}
	outer := NewDataSet()
	outer.Set(Element{Tag: NewTag(0x0008, 0x1140), VR: VRSQ, Value: NewSequenceValue(NewSequence(ds))})
	ds.Set(Element{Tag: TagStudyInstanceUID, VR: VRUI, Value: NewStrings(VRUI, "1.2.3.4.5.6.7.8.9.10.11")})

	var out bytes.Buffer
	if err := EncodeDataSet(&out, outer, ExplicitVRLittleEndian); err != nil {
		t.Fatalf("EncodeDataSet: %v", err)
	}
	if !bytes.Contains(out.Bytes(), groupLenExplicitDataSet("1.2.3.4.5.6.7.8.9.10.11\x00")) {
		t.Errorf("item does not hold the data set with recomputed group lengths\n got: % x", out.Bytes())
	}
}

// groupLenNested builds depth levels of nesting. Each level is an item data set that
// holds a Group Length element and, in the same group, a sequence with the next level.
func groupLenNested(depth int) *DataSet {
	ds := NewDataSet()
	ds.Set(Element{Tag: NewTag(0x0008, 0x0000), VR: VRUL, Value: NewInts(VRUL, 0)})
	if depth == 0 {
		ds.Set(Element{Tag: NewTag(0x0008, 0x1155), VR: VRUI, Value: NewStrings(VRUI, "1.2.3")})
		return ds
	}
	ds.Set(Element{Tag: NewTag(0x0008, 0x1140), VR: VRSQ, Value: NewSequenceValue(NewSequence(groupLenNested(depth - 1)))})
	return ds
}

// Recomputing a group length must not encode a nested sequence once to count it and
// again to write it: with a Group Length element at every level that doubles the work
// per level. The work of a write, measured in allocations, has to grow in step with
// the depth.
func TestGroupLengthRecomputeCostGrowsLinearlyWithDepth(t *testing.T) {
	cost := func(depth int) float64 {
		ds := groupLenNested(depth)
		return testing.AllocsPerRun(1, func() {
			if err := EncodeDataSet(io.Discard, ds, ExplicitVRLittleEndian); err != nil {
				t.Fatalf("EncodeDataSet at depth %d: %v", depth, err)
			}
		})
	}
	shallow, deep := cost(4), cost(16)
	if deep > shallow*8 {
		t.Errorf("allocations at depth 16 = %.0f, at depth 4 = %.0f: the cost is not linear in the depth", deep, shallow)
	}
}

func TestGroupLengthNestedValuesAreConsistent(t *testing.T) {
	var out bytes.Buffer
	if err := EncodeDataSet(&out, groupLenNested(3), ExplicitVRLittleEndian); err != nil {
		t.Fatalf("EncodeDataSet: %v", err)
	}
	ds, err := DecodeDataSet(bytes.NewReader(out.Bytes()), ExplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("DecodeDataSet: %v", err)
	}
	// The top-level Group Length counts everything after its own 12-byte element.
	got, _ := ds.GetInt(NewTag(0x0008, 0x0000))
	if want := int64(out.Len() - 12); got != want {
		t.Errorf("top-level group length = %d, want %d", got, want)
	}
}

// A Group Length element that was read as a deferred value is recomputed like one
// that was read in line.
func TestDeferredGroupLengthIsRecomputedOnWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deferred.dcm")
	if err := os.WriteFile(path, part10WithRawMain(t, groupLenExplicitDataSet("1.2.3.4\x00")), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	f, err := ReadFile(path, WithDeferredValues(0))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if e, _ := f.DataSet.Get(NewTag(0x0020, 0x0000)); e.Value != nil {
		if _, deferred := e.Value.(*DeferredValue); !deferred {
			t.Fatalf("group length was not deferred (%T); the test does not cover the deferred path", e.Value)
		}
	}
	f.DataSet.Set(Element{Tag: TagStudyInstanceUID, VR: VRUI, Value: NewStrings(VRUI, "1.2.3.4.5.6.7.8.9.10.11")})

	var out bytes.Buffer
	if err := Write(&out, f); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if want := groupLenExplicitDataSet("1.2.3.4.5.6.7.8.9.10.11\x00"); !bytes.HasSuffix(out.Bytes(), want) {
		t.Errorf("deferred group length was not recomputed\nwant suffix: % x\n        got: % x", want, out.Bytes())
	}
}

// A Group Length value that disagrees with its group is not kept. A data set that is
// read and written without a change is written with the correct count, as PS3.5 7.2
// requires of a Group Length element that is present, so the round trip is not
// byte-identical. Every other byte is unchanged.
func TestStaleGroupLengthIsReplacedWithTheCorrectCount(t *testing.T) {
	group20 := groupLenExplicit(0x0020, 0x000D, "UI", []byte("1.2.3.4\x00"))
	if len(group20) != 16 {
		t.Fatalf("group 0020 is %d bytes, want 16", len(group20))
	}
	in := slices.Concat(groupLenExplicit(0x0020, 0x0000, "UL", groupLenUL(999)), group20)
	want := slices.Concat(groupLenExplicit(0x0020, 0x0000, "UL", groupLenUL(16)), group20)

	ds, err := DecodeDataSet(bytes.NewReader(in), ExplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("DecodeDataSet: %v", err)
	}
	var out bytes.Buffer
	if err := EncodeDataSet(&out, ds, ExplicitVRLittleEndian); err != nil {
		t.Fatalf("EncodeDataSet: %v", err)
	}
	if !bytes.Equal(out.Bytes(), want) {
		t.Errorf("stale group length was not replaced with the count of its group\nwant: % x\n got: % x", want, out.Bytes())
	}
}

// groupLenExplicitBE encodes one Explicit VR Big Endian element in the short header
// form (2-byte length).
func groupLenExplicitBE(group, element uint16, vr string, value []byte) []byte {
	bo := binary.BigEndian
	b := bo.AppendUint16(nil, group)
	b = bo.AppendUint16(b, element)
	b = append(b, vr...)
	b = bo.AppendUint16(b, uint16(len(value)))
	return append(b, value...)
}

// groupLenUNBE encodes one Explicit VR Big Endian element of VR UN, which takes the
// long header form (2 reserved bytes, 4-byte length).
func groupLenUNBE(group, element uint16, value []byte) []byte {
	bo := binary.BigEndian
	b := bo.AppendUint16(nil, group)
	b = bo.AppendUint16(b, element)
	b = append(b, "UN"...)
	b = append(b, 0, 0)
	b = bo.AppendUint32(b, uint32(len(value)))
	return append(b, value...)
}

// The value field of a UN element is not byte-swapped: it keeps the little-endian
// order of the encoding it came from (PS3.5 6.2.2). A Group Length element read as
// UN is rewritten as a little-endian count under Explicit VR Big Endian too. Under
// Implicit VR the dictionary has no Group Length entries, so every one is read as UN.
func TestUNGroupLengthStaysLittleEndianUnderBigEndian(t *testing.T) {
	group20BE := slices.Concat(
		groupLenExplicitBE(0x0020, 0x000D, "UI", []byte("1.2.3.4\x00")),
		groupLenExplicitBE(0x0020, 0x000E, "UI", []byte("1.2.3.4.5\x00")),
	)
	want := slices.Concat(groupLenUNBE(0x0020, 0x0000, groupLenUL(len(group20BE))), group20BE)

	cases := map[string]struct {
		ts TransferSyntax
		in []byte
	}{
		"read as Explicit VR Big Endian with VR UN on the wire": {ExplicitVRBigEndian, want},
		"read as Implicit VR Little Endian":                     {ImplicitVRLittleEndian, groupLenImplicitDataSet("1.2.3.4\x00")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ds, err := DecodeDataSet(bytes.NewReader(tc.in), tc.ts)
			if err != nil {
				t.Fatalf("DecodeDataSet: %v", err)
			}
			if e, _ := ds.Get(NewTag(0x0020, 0x0000)); e.VR != VRUN {
				t.Fatalf("group length was read as %s, want UN; the test does not cover the UN path", e.VR)
			}
			var out bytes.Buffer
			if err := EncodeDataSet(&out, ds, ExplicitVRBigEndian); err != nil {
				t.Fatalf("EncodeDataSet: %v", err)
			}
			if !bytes.Equal(out.Bytes(), want) {
				t.Errorf("UN group length is not a little-endian count\nwant: % x\n got: % x", want, out.Bytes())
			}
		})
	}
}

// An element at (gggg,0000) that is not a single 4-byte UL count is not a Group
// Length the writer understands. It is written as it was read.
func TestMalformedGroupLengthIsWrittenAsRead(t *testing.T) {
	in := slices.Concat(
		groupLenExplicit(0x0020, 0x0000, "US", []byte{0x07, 0x00}),
		groupLenExplicit(0x0020, 0x000D, "UI", []byte("1.2.3.4\x00")),
	)
	ds, err := DecodeDataSet(bytes.NewReader(in), ExplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("DecodeDataSet: %v", err)
	}
	var out bytes.Buffer
	if err := EncodeDataSet(&out, ds, ExplicitVRLittleEndian); err != nil {
		t.Fatalf("EncodeDataSet: %v", err)
	}
	if !bytes.Equal(out.Bytes(), in) {
		t.Errorf("malformed group length element was changed\n in: % x\nout: % x", in, out.Bytes())
	}
}
