package dicom_test

import (
	"bytes"
	"testing"

	"github.com/codeninja55/go-radx/dicom"
)

const encapsulatedPDFStorage = "1.2.840.10008.5.1.4.1.1.104.1"

// An Encapsulated PDF object needs no helper to give its document back: the document
// is the OB value of Encapsulated Document (0042,0011). An OB value of odd length is
// padded with one trailing NULL byte (PS3.5 6.2), so a document of odd length comes
// back with one padding byte. Encapsulated Document Length (0042,0015) holds the
// length of the document itself (PS3.3 C.24.2), and the caller trims to it.
func TestEncapsulatedPDFDocumentIsTheValueTrimmedToItsDocumentLength(t *testing.T) {
	document := oddLengthPDF(t)
	read := readEncapsulatedPDF(t, document, true)
	if got, _ := read.GetString(dicom.TagMIMETypeOfEncapsulatedDocument); got != "application/pdf" {
		t.Errorf("MIME Type of Encapsulated Document = %q, want application/pdf", got)
	}
	stored := encapsulatedDocumentValue(t, read)
	if len(stored) != len(document)+1 {
		t.Fatalf("stored value has %d bytes, want the document plus one padding byte (%d)", len(stored), len(document)+1)
	}

	length, ok := read.GetInt(dicom.TagEncapsulatedDocumentLength)
	if !ok || length != int64(len(document)) {
		t.Fatalf("Encapsulated Document Length = %d (present %v), want %d", length, ok, len(document))
	}
	if !bytes.Equal(stored[:length], document) {
		t.Errorf("the value trimmed to Encapsulated Document Length differs from the document")
	}
}

// Encapsulated Document Length is Type 3. Without it the caller cannot tell the
// padding byte from a last byte of the document (PS3.3 C.24.2): the value is the
// document plus one NULL byte, and nothing in the object says so.
func TestEncapsulatedPDFDocumentWithoutItsLengthKeepsThePaddingByte(t *testing.T) {
	document := oddLengthPDF(t)
	read := readEncapsulatedPDF(t, document, false)
	if _, ok := read.Get(dicom.TagEncapsulatedDocumentLength); ok {
		t.Fatal("Encapsulated Document Length is present, want it absent")
	}
	stored := encapsulatedDocumentValue(t, read)
	want := append(bytes.Clone(document), 0x00)
	if !bytes.Equal(stored, want) {
		t.Errorf("stored value has %d bytes, want the document and one NULL byte (%d)", len(stored), len(want))
	}
}

func oddLengthPDF(t *testing.T) []byte {
	t.Helper()
	document := []byte("%PDF-1.7\nsynthetic document of an odd length\n%%EOF\n")
	if len(document)%2 == 0 {
		t.Fatal("the document must have an odd length to show the padding byte")
	}
	return document
}

func encapsulatedDocumentValue(t *testing.T, ds *dicom.DataSet) []byte {
	t.Helper()
	e, ok := ds.Get(dicom.TagEncapsulatedDocument)
	if !ok {
		t.Fatal("Encapsulated Document is absent after the read")
	}
	value, ok := e.Value.(*dicom.Bytes)
	if !ok {
		t.Fatalf("Encapsulated Document value is %T, want *dicom.Bytes", e.Value)
	}
	return value.Bytes()
}

// readEncapsulatedPDF writes an Encapsulated PDF object that holds document, with or
// without Encapsulated Document Length, and reads it back.
func readEncapsulatedPDF(t *testing.T, document []byte, withLength bool) *dicom.DataSet {
	t.Helper()
	ds := dicom.NewDataSet()
	ds.SetString(dicom.TagSOPClassUID, encapsulatedPDFStorage)
	ds.SetString(dicom.TagSOPInstanceUID, "1.2.826.0.1.3680043.8.498.300000001")
	ds.SetString(dicom.TagMIMETypeOfEncapsulatedDocument, "application/pdf")
	if withLength {
		ds.Set(dicom.Element{
			Tag:   dicom.TagEncapsulatedDocumentLength,
			VR:    dicom.VRUL,
			Value: dicom.NewInts(dicom.VRUL, int64(len(document))),
		})
	}
	ds.Set(dicom.Element{
		Tag:   dicom.TagEncapsulatedDocument,
		VR:    dicom.VROB,
		Value: dicom.NewBytes(dicom.VROB, document),
	})
	file := &dicom.File{
		Meta: &dicom.FileMeta{
			MediaStorageSOPClassUID:    encapsulatedPDFStorage,
			MediaStorageSOPInstanceUID: "1.2.826.0.1.3680043.8.498.300000001",
			TransferSyntaxUID:          dicom.ExplicitVRLittleEndian,
			ImplementationClassUID:     "1.2.826.0.1.3680043.8.498.1",
		},
		DataSet: ds,
	}
	var encoded bytes.Buffer
	if err := dicom.Write(&encoded, file); err != nil {
		t.Fatalf("Write: %v", err)
	}

	read, err := dicom.Read(bytes.NewReader(encoded.Bytes()))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	return read.DataSet
}
