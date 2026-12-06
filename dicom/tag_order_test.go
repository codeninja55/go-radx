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
