package dicom_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codeninja55/go-radx/dicom"
)

const encapsulatedPDFStorage = "1.2.840.10008.5.1.4.1.1.104.1"

// The document of an Encapsulated PDF object is the OB value of Encapsulated Document
// (0042,0011). An OB value of odd length is padded with one trailing NULL byte
// (PS3.5 6.2), so the stored value of a document of odd length has one padding byte.
// Encapsulated Document Length (0042,0015) holds the length of the document itself
// (PS3.3 C.24.2). This test shows the stored value; DataSet.EncapsulatedDocument
// applies the rule.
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
	read, err := dicom.Read(bytes.NewReader(encapsulatedPDFFile(t, document, withLength)))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	return read.DataSet
}

// encapsulatedPDFFile returns the Part 10 bytes of an Encapsulated PDF object that
// holds document, with or without Encapsulated Document Length.
func encapsulatedPDFFile(t *testing.T, document []byte, withLength bool) []byte {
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
	return encoded.Bytes()
}

func TestEncapsulatedDocumentLengthState(t *testing.T) {
	padded := []byte("%PDF-1.7\n\x00\x00\x00") // 12 bytes, last byte NULL
	unpadded := []byte("%PDF-1.7\nEOF")        // 12 bytes, last byte not NULL
	odd := []byte("%PDF-1.7\nE\x00")           // 11 bytes, last byte NULL
	ints := func(vals ...int64) *dicom.Element {
		return &dicom.Element{
			Tag:   dicom.TagEncapsulatedDocumentLength,
			VR:    dicom.VRUL,
			Value: dicom.NewInts(dicom.VRUL, vals...),
		}
	}
	tests := []struct {
		name   string
		value  []byte
		length *dicom.Element
		want   []byte
		state  dicom.EncapsulatedLengthState
	}{
		{"length equals the value length", padded, ints(12), padded, dicom.EncapsulatedLengthMatches},
		{"length is one less and the last byte is NULL", padded, ints(11), padded[:11], dicom.EncapsulatedLengthMatches},
		{"length element is absent", padded, nil, padded, dicom.EncapsulatedLengthAbsent},
		{"length element has no value", padded, ints(), padded, dicom.EncapsulatedLengthAbsent},
		{"length is one less and the last byte is not NULL", unpadded, ints(11), unpadded, dicom.EncapsulatedLengthDisagrees},
		{"stored length is odd and the length is one less", odd, ints(10), odd, dicom.EncapsulatedLengthDisagrees},
		{"length element holds two values", padded, ints(11, 12), padded, dicom.EncapsulatedLengthDisagrees},
		{"length is larger than the value length", padded, ints(40), padded, dicom.EncapsulatedLengthDisagrees},
		{"length is much smaller than the value length", padded, ints(4), padded, dicom.EncapsulatedLengthDisagrees},
		{
			"length element holds no integer", padded,
			&dicom.Element{
				Tag:   dicom.TagEncapsulatedDocumentLength,
				VR:    dicom.VRUN,
				Value: dicom.NewBytes(dicom.VRUN, []byte{11, 0, 0, 0}),
			},
			padded, dicom.EncapsulatedLengthDisagrees,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ds := dicom.NewDataSet()
			ds.SetString(dicom.TagMIMETypeOfEncapsulatedDocument, "application/pdf")
			if tt.length != nil {
				ds.Set(*tt.length)
			}
			ds.Set(dicom.Element{
				Tag:   dicom.TagEncapsulatedDocument,
				VR:    dicom.VROB,
				Value: dicom.NewBytes(dicom.VROB, tt.value),
			})

			doc, err := ds.EncapsulatedDocument()
			if err != nil {
				t.Fatalf("EncapsulatedDocument: %v", err)
			}
			if !bytes.Equal(doc.Bytes, tt.want) {
				t.Errorf("Bytes has %d bytes, want %d", len(doc.Bytes), len(tt.want))
			}
			if doc.Length != tt.state {
				t.Errorf("Length = %v, want %v", doc.Length, tt.state)
			}
			if doc.MIMEType != "application/pdf" {
				t.Errorf("MIMEType = %q, want application/pdf", doc.MIMEType)
			}
		})
	}
}

// A document of odd length that went through a write and a read comes back exact
// when the writer stored its length.
func TestEncapsulatedDocumentOfAReadFileIsExactWithItsLength(t *testing.T) {
	document := oddLengthPDF(t)

	doc, err := readEncapsulatedPDF(t, document, true).EncapsulatedDocument()
	if err != nil {
		t.Fatalf("EncapsulatedDocument: %v", err)
	}
	if !bytes.Equal(doc.Bytes, document) || doc.Length != dicom.EncapsulatedLengthMatches {
		t.Errorf("got %d bytes and state %v, want the %d document bytes and the state matches",
			len(doc.Bytes), doc.Length, len(document))
	}

	doc, err = readEncapsulatedPDF(t, document, false).EncapsulatedDocument()
	if err != nil {
		t.Fatalf("EncapsulatedDocument: %v", err)
	}
	if len(doc.Bytes) != len(document)+1 || doc.Length != dicom.EncapsulatedLengthAbsent {
		t.Errorf("got %d bytes and state %v, want the document plus the pad byte and the state absent",
			len(doc.Bytes), doc.Length)
	}
}

func TestEncapsulatedDocumentWithoutAMIMEType(t *testing.T) {
	ds := dicom.NewDataSet()
	ds.Set(dicom.Element{
		Tag:   dicom.TagEncapsulatedDocument,
		VR:    dicom.VROB,
		Value: dicom.NewBytes(dicom.VROB, []byte("%PDF-1.7\nEOF")),
	})

	doc, err := ds.EncapsulatedDocument()
	if err != nil {
		t.Fatalf("EncapsulatedDocument: %v", err)
	}
	if doc.MIMEType != "" || len(doc.Bytes) != 12 {
		t.Errorf("MIMEType = %q with %d bytes, want an empty MIME type and 12 bytes", doc.MIMEType, len(doc.Bytes))
	}
}

// A length element with a signed VR can hold a negative number. With an empty
// document, that number is the stored length less one.
func TestEncapsulatedDocumentThatIsEmptyWithANegativeLengthDisagrees(t *testing.T) {
	ds := dicom.NewDataSet()
	ds.Set(dicom.Element{
		Tag:   dicom.TagEncapsulatedDocumentLength,
		VR:    dicom.VRSL,
		Value: dicom.NewInts(dicom.VRSL, -1),
	})
	ds.Set(dicom.Element{
		Tag:   dicom.TagEncapsulatedDocument,
		VR:    dicom.VROB,
		Value: dicom.NewBytes(dicom.VROB, nil),
	})

	doc, err := ds.EncapsulatedDocument()
	if err != nil {
		t.Fatalf("EncapsulatedDocument: %v", err)
	}
	if len(doc.Bytes) != 0 || doc.Length != dicom.EncapsulatedLengthDisagrees {
		t.Errorf("got %d bytes and state %v, want no bytes and the state disagrees", len(doc.Bytes), doc.Length)
	}
}

func TestEncapsulatedDocumentAbsentIsAValueError(t *testing.T) {
	_, err := dicom.NewDataSet().EncapsulatedDocument()
	requireEncapsulatedDocumentError(t, err)
}

// The reader parses a value of undefined length, other than Pixel Data, as a
// sequence. Such an Encapsulated Document has no byte value to return.
func TestEncapsulatedDocumentOfUndefinedLengthIsAValueError(t *testing.T) {
	file := &dicom.File{
		Meta: &dicom.FileMeta{
			MediaStorageSOPClassUID:    encapsulatedPDFStorage,
			MediaStorageSOPInstanceUID: "1.2.826.0.1.3680043.8.498.300000001",
			TransferSyntaxUID:          dicom.ExplicitVRLittleEndian,
			ImplementationClassUID:     "1.2.826.0.1.3680043.8.498.1",
		},
		DataSet: dicom.NewDataSet(),
	}
	file.DataSet.SetString(dicom.TagSOPClassUID, encapsulatedPDFStorage)
	var encoded bytes.Buffer
	if err := dicom.Write(&encoded, file); err != nil {
		t.Fatalf("Write: %v", err)
	}
	encoded.Write([]byte{
		0x42, 0x00, 0x11, 0x00, 'O', 'B', 0x00, 0x00, 0xFF, 0xFF, 0xFF, 0xFF, // (0042,0011) OB, undefined length
		0xFE, 0xFF, 0xDD, 0xE0, 0x00, 0x00, 0x00, 0x00, // Sequence Delimitation Item
	})
	read, err := dicom.Read(bytes.NewReader(encoded.Bytes()))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	_, err = read.DataSet.EncapsulatedDocument()
	requireEncapsulatedDocumentError(t, err)
}

func TestEncapsulatedDocumentThatCannotBeLoadedIsAValueError(t *testing.T) {
	document := bytes.Repeat([]byte("synthetic document text "), 200)
	path := filepath.Join(t.TempDir(), "encapsulated.dcm")
	if err := os.WriteFile(path, encapsulatedPDFFile(t, document, true), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	file, err := dicom.ReadFile(path, dicom.WithDeferredValues(1024))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	_, err = file.DataSet.EncapsulatedDocument()
	requireEncapsulatedDocumentError(t, err)
	if _, ok := errors.AsType[*dicom.DeferredLoadError](err); !ok {
		t.Errorf("error %v does not wrap a *dicom.DeferredLoadError", err)
	}
	if strings.Contains(err.Error(), "synthetic") {
		t.Errorf("error text holds document bytes: %v", err)
	}
}

func TestEncapsulatedDocumentLeavesTheDataSetAsItWas(t *testing.T) {
	document := oddLengthPDF(t)
	before := writeDataSet(t, readEncapsulatedPDF(t, document, true))

	ds := readEncapsulatedPDF(t, document, true)
	doc, err := ds.EncapsulatedDocument()
	if err != nil {
		t.Fatalf("EncapsulatedDocument: %v", err)
	}
	for i := range doc.Bytes {
		doc.Bytes[i] = 'X'
	}
	doc.Bytes = append(doc.Bytes, "more"...)

	if after := writeDataSet(t, ds); !bytes.Equal(after, before) {
		t.Error("the data set written after the call differs from the one written before")
	}
}

func requireEncapsulatedDocumentError(t *testing.T, err error) {
	t.Helper()
	valueErr, ok := errors.AsType[*dicom.ValueError](err)
	if !ok {
		t.Fatalf("error is %T (%v), want a *dicom.ValueError", err, err)
	}
	if valueErr.Tag != dicom.TagEncapsulatedDocument {
		t.Errorf("error names tag %s, want %s", valueErr.Tag, dicom.TagEncapsulatedDocument)
	}
}

func writeDataSet(t *testing.T, ds *dicom.DataSet) []byte {
	t.Helper()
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
	return encoded.Bytes()
}
