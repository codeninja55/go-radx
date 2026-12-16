package pdftext_test

import (
	"bytes"
	"context"
	"fmt"

	"github.com/codeninja55/go-radx/pdftext"
)

func ExampleExtractor_Extract() {
	extractor, err := pdftext.New()
	if err != nil {
		fmt.Println(err)
		return
	}
	defer extractor.Close()

	document := reportPDF() // the bytes of a PDF
	doc, err := extractor.Extract(context.Background(), bytes.NewReader(document), int64(len(document)))
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, page := range doc.Pages {
		fmt.Printf("page %d (%s): %q\n", page.Number, page.Status, page.Text)
	}
	// Output:
	// page 1 (text): "Findings: no acute abnormality.\nImpression: normal study."
	// page 2 (text): "Second page of the fixture report."
}
