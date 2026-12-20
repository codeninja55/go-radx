package dicom

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// Assemble the element headers, value lengths and padding independently of Write.
func paddedMetaFile(pad byte, syntax string) []byte {
	var group []byte
	for _, field := range []struct {
		tag   byte
		value string
	}{
		{0x02, "1.2.840.10008.5.1.4.1.1.7"},
		{0x03, "1.2.3.4.5"},
		{0x10, syntax},
		{0x12, "1.2.5"},
	} {
		value := []byte(field.value)
		if len(value)%2 != 0 {
			value = append(value, pad)
		}
		group = append(group, 2, 0, field.tag, 0, 'U', 'I', byte(len(value)), 0)
		group = append(group, value...)
	}
	raw := append(make([]byte, 128), "DICM"...)
	raw = append(raw, 2, 0, 0, 0, 'U', 'L', 4, 0, byte(len(group)), 0, 0, 0)
	raw = append(raw, group...)
	return append(raw, 8, 0, 0x60, 0, 'C', 'S', 2, 0, 'C', 'T')
}

func metaUIDBytes(t *testing.T, raw []byte, tag byte) []byte {
	t.Helper()
	start := bytes.Index(raw, []byte{2, 0, tag, 0, 'U', 'I'})
	if start < 0 || start+8 > len(raw) {
		t.Fatalf("missing File Meta UID (0002,%04x)", tag)
	}
	end := start + 8 + int(binary.LittleEndian.Uint16(raw[start+6:]))
	if end > len(raw) {
		t.Fatal("truncated UID")
	}
	return raw[start:end]
}

func TestFileMetaUIDPadding(t *testing.T) {
	for _, tc := range []struct {
		name string
		pad  byte
		edit bool
	}{
		{"space", ' ', false},
		{"null", 0, false},
		{"edited space", ' ', true},
		{"edited null", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := paddedMetaFile(tc.pad, string(ExplicitVRLittleEndian))
			f, err := Read(bytes.NewReader(input))
			if err != nil {
				t.Fatal(err)
			}
			f.DataSet.SetString(TagModality, "MR")
			if tc.edit {
				f.Meta.MediaStorageSOPInstanceUID = "2.3.4"
			}
			var out bytes.Buffer
			if err := Write(&out, f); err != nil {
				t.Fatal(err)
			}
			for _, tag := range []byte{2, 3, 0x10, 0x12} {
				want := metaUIDBytes(t, input, tag)
				if tc.edit && tag == 3 {
					want = []byte("\x02\x00\x03\x00UI\x06\x002.3.4\x00")
				}
				if got := metaUIDBytes(t, out.Bytes(), tag); !bytes.Equal(got, want) {
					t.Errorf("element %04x: got %x want %x", tag, got, want)
				}
			}
			reread, err := Read(bytes.NewReader(out.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := reread.DataSet.GetString(TagModality); got != "MR" {
				t.Fatal("unrelated edit lost")
			}
		})
	}
}

func TestFileMetaUIDValidation(t *testing.T) {
	for _, value := range []string{"1.2.3.45 \x00", "1.2.3.45  ", "1.2.3.4.X "} {
		raw := paddedMetaFile(0, string(ExplicitVRLittleEndian))
		copy(metaUIDBytes(t, raw, 3)[8:], value)
		f, err := Read(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := Write(&out, f); err == nil {
			t.Fatal("accepted malformed UID padding or content")
		}
	}
	for _, syntax := range []string{"1.2.3", "1..22", string(ExplicitVRLittleEndian) + "  "} {
		if _, err := Read(bytes.NewReader(paddedMetaFile(' ', syntax))); err == nil {
			t.Fatal("accepted unsupported or malformed transfer syntax")
		}
	}
	f, err := Read(bytes.NewReader(paddedMetaFile(' ', string(ExplicitVRLittleEndian))))
	if err != nil {
		t.Fatal(err)
	}
	for _, uid := range []SOPInstanceUID{"1.2.3.4.5 ", "1.02.33", "1..23"} {
		f.Meta.MediaStorageSOPInstanceUID = uid
		var buf bytes.Buffer
		if err := Write(&buf, f); err == nil {
			t.Fatal("accepted invalid edited UID")
		}
	}
}

func TestSpacePaddedSOPClassWriteBack(t *testing.T) {
	raw := paddedMetaFile(0, string(ExplicitVRLittleEndian))
	uid := metaUIDBytes(t, raw, 2)
	uid[len(uid)-1] = ' '
	f, err := Read(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	f.DataSet.SetString(TagModality, "MR")
	var out bytes.Buffer
	if err := Write(&out, f); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(uid, metaUIDBytes(t, out.Bytes(), 2)) {
		t.Fatal("SOP class element changed")
	}
}
