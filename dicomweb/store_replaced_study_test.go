package dicomweb

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
)

// replacementStudy is a replacement Study Instance UID in the UUID-derived 2.25 form
// (PS3.5 B.2), the form a system uses when it derives a study identity of its own.
const replacementStudy = "2.25.127261031222249537474267247484122716567"

// pixelDataTail returns the encoded object from its encapsulated Pixel Data element to
// its end: the element header as encoded (the VR is OB or OW), then the fragment
// stream with its Basic Offset Table and delimiter.
func pixelDataTail(t *testing.T, encoded []byte) []byte {
	t.Helper()
	tag := []byte{0xE0, 0x7F, 0x10, 0x00}
	undefinedLength := []byte{0xFF, 0xFF, 0xFF, 0xFF}
	for end := len(encoded); ; {
		i := bytes.LastIndex(encoded[:end], tag)
		if i < 0 {
			t.Fatal("object holds no encapsulated Pixel Data element")
		}
		if i+12 <= len(encoded) && bytes.Equal(encoded[i+8:i+12], undefinedLength) {
			return encoded[i:]
		}
		end = i
	}
}

func nestedValue(t *testing.T, ds *dicom.DataSet, sequence, tag dicom.Tag) string {
	t.Helper()
	seq, ok := ds.GetSequence(sequence)
	if !ok {
		t.Fatalf("%s is not a sequence", sequence)
	}
	for item := range seq.Items() {
		v, _ := item.DataSet.GetString(tag)
		return v
	}
	t.Fatalf("%s has no item", sequence)
	return ""
}

func singleItemSequence(tag dicom.Tag, item *dicom.DataSet) dicom.Element {
	return dicom.Element{Tag: tag, VR: dicom.VRSQ, Value: dicom.NewSequenceValue(dicom.NewSequence(item))}
}

// The sequence a gateway runs on a compressed instance before it stores it under
// another study: read, replace the Study Instance UID, record the previous value, store.
// The compressed pixel data must arrive byte for byte, and every UID other than the
// top-level Study Instance UID must arrive as it was read.
func TestStoreFilesKeepsACompressedInstanceAfterAStudyInstanceUIDReplacement(t *testing.T) {
	fixtures := map[string]string{
		"JPEG 2000":      "liver_j2k.dcm",
		"RLE Lossless":   "liver_rle.dcm",
		"JPEG-LS":        "MR_small_jpeg_ls_lossless.dcm",
		"JPEG Baseline":  "SC_jpeg_no_color_transform.dcm",
		"JPEG Lossless":  "JPGLosslessP14SV1_1s_1f_8b.dcm",
		"HTJ2K Lossless": "HTJ2KLossless_08_RGB.dcm",
	}
	for name, fixture := range fixtures {
		t.Run(name, func(t *testing.T) {
			original, err := os.ReadFile(filepath.Join("..", "testdata", "dicom", fixture))
			if err != nil {
				t.Fatalf("ReadFile: %v", err)
			}
			f, err := dicom.Read(bytes.NewReader(original))
			if err != nil {
				t.Fatalf("dicom.Read: %v", err)
			}
			if !f.Meta.TransferSyntaxUID.IsEncapsulated() {
				t.Fatalf("fixture transfer syntax %s is not compressed", f.Meta.TransferSyntaxUID)
			}
			study, _ := f.DataSet.GetString(dicom.TagStudyInstanceUID)
			series, _ := f.DataSet.GetString(dicom.TagSeriesInstanceUID)
			sop, _ := f.DataSet.GetString(dicom.TagSOPInstanceUID)
			if sop == "" {
				t.Fatal("fixture lacks a SOP Instance UID")
			}
			// Some codec fixtures hold no study or series identity. They get a
			// synthetic one, so the same sequence runs for every compressed family.
			if study == "" {
				study = "1.2.826.0.1.3680043.8.498.123456789012345678901234567890"
				f.DataSet.SetString(dicom.TagStudyInstanceUID, study)
			}
			if series == "" {
				series = "1.2.826.0.1.3680043.8.498.200000002"
				f.DataSet.SetString(dicom.TagSeriesInstanceUID, series)
			}

			// Both kinds of nested study reference must be present: one that holds the
			// study as a Study Instance UID, one that holds it as a Referenced SOP
			// Instance UID. A fixture keeps the reference it has; an absent or empty
			// sequence gets one item.
			if seq, ok := f.DataSet.GetSequence(dicom.TagRequestAttributesSequence); !ok || seq.Len() == 0 {
				request := dicom.NewDataSet()
				request.SetString(dicom.TagStudyInstanceUID, study)
				f.DataSet.Set(singleItemSequence(dicom.TagRequestAttributesSequence, request))
			}
			if seq, ok := f.DataSet.GetSequence(dicom.TagReferencedStudySequence); !ok || seq.Len() == 0 {
				referenced := dicom.NewDataSet()
				referenced.SetString(dicom.TagReferencedSOPInstanceUID, study)
				f.DataSet.Set(singleItemSequence(dicom.TagReferencedStudySequence, referenced))
			}
			requestStudy := nestedValue(t, f.DataSet, dicom.TagRequestAttributesSequence, dicom.TagStudyInstanceUID)
			referencedStudy := nestedValue(t, f.DataSet, dicom.TagReferencedStudySequence, dicom.TagReferencedSOPInstanceUID)
			if requestStudy != study && referencedStudy != study {
				t.Fatal("no nested study reference holds the Study Instance UID of the file")
			}

			previous, err := f.DataSet.ReplaceStudyInstanceUID(replacementStudy)
			if err != nil {
				t.Fatalf("ReplaceStudyInstanceUID: %v", err)
			}
			err = f.DataSet.AppendOriginalAttributes(dicom.OriginalAttributes{
				ModifiedAt:      time.Date(2026, 12, 14, 1, 2, 3, 0, time.UTC),
				ModifyingSystem: "SYNTH_GATEWAY",
				Reason:          dicom.ReasonCoerce,
				Previous:        previous,
			})
			if err != nil {
				t.Fatalf("AppendOriginalAttributes: %v", err)
			}

			backend := &postedBackend{}
			srv, err := NewServer(WithStoreBackend(backend))
			if err != nil {
				t.Fatalf("NewServer: %v", err)
			}
			hs := httptest.NewServer(srv.Handler())
			t.Cleanup(hs.Close)
			c, err := NewClient(hs.URL, WithHTTPClient(hs.Client()))
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}

			resp, err := c.StoreFiles(t.Context(), f)
			if err != nil {
				t.Fatalf("StoreFiles: %v", err)
			}
			if len(resp.Referenced) != 1 || len(resp.Failed) != 0 {
				t.Fatalf("store response: %d accepted, %d failed, want 1 accepted", len(resp.Referenced), len(resp.Failed))
			}
			if len(backend.posted) != 1 {
				t.Fatalf("server stored %d instances, want 1", len(backend.posted))
			}
			posted := backend.posted[0]

			if posted.TransferSyntax != f.Meta.TransferSyntaxUID {
				t.Errorf("stored transfer syntax = %s, want %s", posted.TransferSyntax, f.Meta.TransferSyntaxUID)
			}
			if !bytes.Equal(pixelDataTail(t, posted.Encoded), pixelDataTail(t, original)) {
				t.Errorf("stored Pixel Data fragment stream differs from the file that was read")
			}

			stored, err := dicom.Read(bytes.NewReader(posted.Encoded))
			if err != nil {
				t.Fatalf("stored object is not a readable Part 10 object: %v", err)
			}
			ds := stored.DataSet
			for what, check := range map[string]struct{ got, want string }{
				"Study Instance UID":                    {firstString(ds, dicom.TagStudyInstanceUID), replacementStudy},
				"Series Instance UID":                   {firstString(ds, dicom.TagSeriesInstanceUID), series},
				"SOP Instance UID":                      {firstString(ds, dicom.TagSOPInstanceUID), sop},
				"Request Attributes Sequence study UID": {nestedValue(t, ds, dicom.TagRequestAttributesSequence, dicom.TagStudyInstanceUID), requestStudy},
				"Referenced Study Sequence instance":    {nestedValue(t, ds, dicom.TagReferencedStudySequence, dicom.TagReferencedSOPInstanceUID), referencedStudy},
			} {
				if check.got != check.want {
					t.Errorf("stored %s = %q, want %q", what, check.got, check.want)
				}
			}

			record, ok := ds.GetSequence(dicom.TagOriginalAttributesSequence)
			if !ok || record.Len() != 1 {
				t.Fatalf("stored object does not hold one Original Attributes Sequence item")
			}
			for item := range record.Items() {
				if got := nestedValue(t, item.DataSet, dicom.TagModifiedAttributesSequence, dicom.TagStudyInstanceUID); got != study {
					t.Errorf("recorded previous Study Instance UID = %q, want %q", got, study)
				}
			}
		})
	}
}

func firstString(ds *dicom.DataSet, tag dicom.Tag) string {
	v, _ := ds.GetString(tag)
	return v
}
