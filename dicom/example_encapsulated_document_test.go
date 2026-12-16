package dicom_test

import (
	"fmt"

	"github.com/codeninja55/go-radx/dicom"
)

func ExampleDataSet_EncapsulatedDocument() {
	// A writer pads a document of odd length with one NULL byte and stores the
	// length of the document in Encapsulated Document Length.
	document := []byte("%PDF-1.7\n%%EOF\n")
	ds := dicom.NewDataSet()
	ds.SetString(dicom.TagMIMETypeOfEncapsulatedDocument, "application/pdf")
	ds.Set(dicom.Element{
		Tag:   dicom.TagEncapsulatedDocumentLength,
		VR:    dicom.VRUL,
		Value: dicom.NewInts(dicom.VRUL, int64(len(document))),
	})
	ds.Set(dicom.Element{
		Tag:   dicom.TagEncapsulatedDocument,
		VR:    dicom.VROB,
		Value: dicom.NewBytes(dicom.VROB, append(document, 0x00)),
	})

	doc, err := ds.EncapsulatedDocument()
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(doc.MIMEType, len(doc.Bytes), doc.Length)
	// Output: application/pdf 15 matches
}
