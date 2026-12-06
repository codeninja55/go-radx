package dicom

import (
	"bytes"
	"slices"
	"testing"
)

func uiElement(tag Tag, uid string) []byte { return rawElement(tag, VRUI, []byte(uid)) }

func TestWithTagOrderViolationsRecordsRepeatedAndOutOfOrderTags(t *testing.T) {
	tests := []struct {
		name string
		main [][]byte
		want []Tag
		// wantInstance is the (0008,0018) value the tolerant reader keeps: the last one.
		wantInstance string
	}{
		{
			name:         "ascending and unique",
			main:         [][]byte{uiElement(TagSOPClassUID, "1.2.3"), uiElement(TagSOPInstanceUID, "1.2.3.4")},
			wantInstance: "1.2.3.4",
		},
		{
			name: "repeated tag keeps the last value",
			main: [][]byte{
				uiElement(TagSOPInstanceUID, "1.2.3.4"),
				uiElement(TagSOPInstanceUID, "1.2.3.5"),
			},
			want:         []Tag{TagSOPInstanceUID},
			wantInstance: "1.2.3.5",
		},
		{
			name: "repeat after a later tag",
			main: [][]byte{
				uiElement(TagSOPInstanceUID, "1.2.3.4"),
				uiElement(TagStudyInstanceUID, "1.2.9"),
				uiElement(TagSOPInstanceUID, "1.2.3.5"),
			},
			want:         []Tag{TagSOPInstanceUID},
			wantInstance: "1.2.3.5",
		},
		{
			name: "lower tag after a higher one",
			main: [][]byte{
				uiElement(TagStudyInstanceUID, "1.2.9"),
				uiElement(TagSOPInstanceUID, "1.2.3.4"),
			},
			want:         []Tag{TagSOPInstanceUID},
			wantInstance: "1.2.3.4",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := part10WithRawMain(t, bytes.Join(tt.main, nil))

			var got []Tag
			f, err := Read(bytes.NewReader(raw), WithTagOrderViolations(&got))
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("violations = %v, want %v", got, tt.want)
			}
			if v, _ := f.DataSet.GetString(TagSOPInstanceUID); v != tt.wantInstance {
				t.Errorf("(0008,0018) = %q, want %q", v, tt.wantInstance)
			}

			plain, err := Read(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("Read without the option: %v", err)
			}
			if v, _ := plain.DataSet.GetString(TagSOPInstanceUID); v != tt.wantInstance {
				t.Errorf("without the option (0008,0018) = %q, want %q", v, tt.wantInstance)
			}

			var fromStream []Tag
			if _, err := DecodeDataSet(bytes.NewReader(bytes.Join(tt.main, nil)), ExplicitVRLittleEndian,
				WithTagOrderViolations(&fromStream)); err != nil {
				t.Fatalf("DecodeDataSet: %v", err)
			}
			if !slices.Equal(fromStream, tt.want) {
				t.Errorf("DecodeDataSet violations = %v, want %v", fromStream, tt.want)
			}
		})
	}
}

// A repeat inside a sequence item is not recorded: the option covers the top-level data
// set only.
func TestWithTagOrderViolationsIgnoresNestedItems(t *testing.T) {
	item := bytes.Join([][]byte{
		uiElement(TagReferencedSOPInstanceUID, "1.2.3.4"),
		uiElement(TagReferencedSOPInstanceUID, "1.2.3.5"),
	}, nil)
	var sq bytes.Buffer
	sq.Write([]byte{0x08, 0x00, 0x40, 0x11, 'S', 'Q', 0, 0, 0xFF, 0xFF, 0xFF, 0xFF}) // (0008,1140) undefined length
	sq.Write([]byte{0xFE, 0xFF, 0x00, 0xE0, byte(len(item)), 0, 0, 0})
	sq.Write(item)
	sq.Write([]byte{0xFE, 0xFF, 0xDD, 0xE0, 0, 0, 0, 0})

	var got []Tag
	if _, err := Read(bytes.NewReader(part10WithRawMain(t, sq.Bytes())), WithTagOrderViolations(&got)); err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("violations = %v, want none", got)
	}
}

func TestWithTagOrderViolationsIsCapped(t *testing.T) {
	var main bytes.Buffer
	for range maxTagOrderViolations + 10 {
		main.Write(uiElement(TagSOPInstanceUID, "1.2.3.4"))
	}
	var got []Tag
	if _, err := Read(bytes.NewReader(part10WithRawMain(t, main.Bytes())), WithTagOrderViolations(&got)); err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(got) != maxTagOrderViolations {
		t.Errorf("recorded %d violations, want the cap %d", len(got), maxTagOrderViolations)
	}
}

// part10WithRawGroup builds a Part 10 stream whose File Meta group and main data set are
// the given element bytes, with a (0002,0000) group length that covers group exactly.
func part10WithRawGroup(group, main []byte) []byte {
	var out bytes.Buffer
	out.Write(make([]byte, 128))
	out.WriteString("DICM")
	gl := []byte{0x02, 0x00, 0x00, 0x00, 'U', 'L', 4, 0, 0, 0, 0, 0}
	gl[8], gl[9] = byte(len(group)), byte(len(group)>>8)
	out.Write(gl)
	out.Write(group)
	out.Write(main)
	return out.Bytes()
}

// A parser that keeps the first value of a repeated File Meta element, or one that reads
// group 0002 until the group changes instead of trusting (0002,0000), sees a different
// File Meta than this reader. The option reports all three shapes.
func TestWithTagOrderViolationsCoversFileMeta(t *testing.T) {
	explicit := uiElement(tagTransferSyntax, string(ExplicitVRLittleEndian))
	implicit := uiElement(tagTransferSyntax, string(ImplicitVRLittleEndian))
	sopClass := uiElement(tagMediaStorageSOPClass, "1.2.3")
	sopInst := uiElement(tagMediaStorageSOPInst, "1.2.3.4")
	main := uiElement(TagSOPInstanceUID, "1.2.3.4")
	tests := []struct {
		name  string
		group []byte
		main  []byte
		want  []Tag
	}{
		{
			name:  "repeated transfer syntax",
			group: bytes.Join([][]byte{sopClass, sopInst, implicit, explicit}, nil),
			main:  main,
			want:  []Tag{tagTransferSyntax},
		},
		{
			name:  "out-of-order File Meta element",
			group: bytes.Join([][]byte{sopInst, sopClass, explicit}, nil),
			main:  main,
			want:  []Tag{tagMediaStorageSOPClass},
		},
		{
			// Both the raw bytes after the group and the parsed main data set show it,
			// so the tag is reported twice.
			name:  "group 0002 element after the declared group",
			group: bytes.Join([][]byte{sopClass, sopInst, explicit}, nil),
			main:  bytes.Join([][]byte{implicit, main}, nil),
			want:  []Tag{tagTransferSyntax, tagTransferSyntax},
		},
		{
			name:  "other group inside the declared group",
			group: bytes.Join([][]byte{sopClass, sopInst, explicit, uiElement(TagSOPClassUID, "1.2.3")}, nil),
			main:  main,
			want:  []Tag{TagSOPClassUID},
		},
		{
			name: "second group length inside the group",
			group: bytes.Join([][]byte{
				{0x02, 0x00, 0x00, 0x00, 'U', 'L', 4, 0, 0, 0, 0, 0}, sopClass, sopInst, explicit,
			}, nil),
			main: main,
			want: []Tag{tagFileMetaGroupLength},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := part10WithRawGroup(tt.group, tt.main)
			var got []Tag
			f, err := Read(bytes.NewReader(raw), WithTagOrderViolations(&got))
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("violations = %v, want %v", got, tt.want)
			}
			if f.Meta.TransferSyntaxUID != ExplicitVRLittleEndian {
				t.Errorf("File Meta transfer syntax = %q, want the last value in the group", f.Meta.TransferSyntaxUID)
			}
			if _, err := Read(bytes.NewReader(raw)); err != nil {
				t.Errorf("Read without the option: %v", err)
			}
		})
	}
}

// A parser that reads group 0002 until the group changes looks at the bytes after the
// declared File Meta group as they are on the wire: still deflated, and in Little Endian
// order whatever the transfer syntax. If they start 02 00 it reads more File Meta.
func TestWithTagOrderViolationsChecksRawBytesAfterFileMeta(t *testing.T) {
	sopClass := uiElement(tagMediaStorageSOPClass, "1.2.3")
	sopInst := uiElement(tagMediaStorageSOPInst, "1.2.3.4")
	meta := func(ts TransferSyntax) []byte {
		return bytes.Join([][]byte{sopClass, sopInst, uiElement(tagTransferSyntax, string(ts))}, nil)
	}
	inflated := uiElement(TagSOPInstanceUID, "1.2.3.4")

	// A fixed-Huffman block holding only end-of-block is the bytes 02 00; a stored block
	// carrying the data set follows it.
	n := uint16(len(inflated))
	startsWith0200 := slices.Concat([]byte{0x02, 0x00},
		[]byte{byte(n), byte(n >> 8), byte(^n), byte(^n >> 8)}, inflated,
		[]byte{0x01, 0x00, 0x00, 0xFF, 0xFF})

	// Explicit VR Big Endian (0200,1000) UI: on the wire 02 00 10 00, which a Little
	// Endian File Meta parser reads as (0002,0010).
	bigEndian := []byte{0x02, 0x00, 0x10, 0x00, 'U', 'I', 0x00, 0x04, '1', '.', '2', 0x00}

	tests := []struct {
		name string
		ts   TransferSyntax
		main []byte
		want []Tag
	}{
		{name: "deflate stream starting 02 00", ts: DeflatedExplicitVRLittleEndian, main: startsWith0200,
			want: []Tag{NewTag(fileMetaGroup, n)}},
		{name: "ordinary deflate stream", ts: DeflatedExplicitVRLittleEndian, main: deflate(t, inflated)},
		{name: "big endian group 0x0200 first", ts: ExplicitVRBigEndian, main: bigEndian,
			want: []Tag{tagTransferSyntax}},
		{name: "ordinary big endian", ts: ExplicitVRBigEndian,
			main: []byte{0x00, 0x08, 0x00, 0x18, 'U', 'I', 0x00, 0x04, '1', '.', '2', 0x00}},
		// The raw bytes do not start 02 00 in the next two cases, but the parsed main data
		// set opens with a group 0002 element that a parser may take for File Meta.
		{name: "deflated data set opening with group 0002", ts: DeflatedExplicitVRLittleEndian,
			main: deflate(t, slices.Concat(uiElement(tagTransferSyntax, string(ImplicitVRLittleEndian)), inflated)),
			want: []Tag{tagTransferSyntax}},
		{name: "big endian data set opening with group 0002", ts: ExplicitVRBigEndian,
			main: slices.Concat(
				[]byte{0x00, 0x02, 0x00, 0x10, 'U', 'I', 0x00, 0x04, '1', '.', '2', 0x00},
				[]byte{0x00, 0x08, 0x00, 0x18, 'U', 'I', 0x00, 0x04, '1', '.', '2', 0x00}),
			want: []Tag{tagTransferSyntax}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := part10WithRawGroup(meta(tt.ts), tt.main)
			var got []Tag
			if _, err := Read(bytes.NewReader(raw), WithTagOrderViolations(&got)); err != nil {
				t.Fatalf("Read: %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("violations = %v, want %v", got, tt.want)
			}
			if _, err := Read(bytes.NewReader(raw)); err != nil {
				t.Errorf("Read without the option: %v", err)
			}
		})
	}
}

// The cap counts the tags one read records, not what the caller's slice already holds.
func TestWithTagOrderViolationsCapCountsOnlyThisRead(t *testing.T) {
	got := make([]Tag, maxTagOrderViolations)
	raw := part10WithRawMain(t, bytes.Join([][]byte{
		uiElement(TagSOPInstanceUID, "1.2.3.4"), uiElement(TagSOPInstanceUID, "1.2.3.4"),
	}, nil))
	if _, err := Read(bytes.NewReader(raw), WithTagOrderViolations(&got)); err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(got) != maxTagOrderViolations+1 || got[maxTagOrderViolations] != TagSOPInstanceUID {
		t.Errorf("recorded %v after the %d existing entries, want one (0008,0018)", got[maxTagOrderViolations:], maxTagOrderViolations)
	}
}
