package pdftext_test

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
	"testing"

	"github.com/giraffesyo/pdf/pdftest"
)

// The fixtures are built in memory from synthetic content. No fixture holds patient
// data, and the repository holds no binary PDF.

const fontResources = "<< /Font << /F1 3 0 R >> >>"

const (
	pageOneText = "Findings: no acute abnormality.\nImpression: normal study."
	pageTwoText = "Second page of the fixture report."
)

// textStream renders a content stream that shows each line of text on its own line.
func textStream(text string) string {
	var b strings.Builder
	b.WriteString("BT /F1 12 Tf 72 720 Td")
	for i, line := range strings.Split(text, "\n") {
		if i > 0 {
			b.WriteString(" 0 -14 Td")
		}
		fmt.Fprintf(&b, " (%s) Tj", line)
	}
	b.WriteString(" ET")
	return b.String()
}

// twoPages builds a PDF of two pages from two content stream objects.
func twoPages(first, second string) []byte {
	return pdftest.Build(1,
		pdftest.Catalog(2), pdftest.Pages(4, 6), pdftest.Helvetica(),
		pdftest.Page(2, 5, fontResources), first,
		pdftest.Page(2, 7, fontResources), second)
}

func reportPDF() []byte {
	return twoPages(pdftest.Stream("", textStream(pageOneText)), pdftest.Stream("", textStream(pageTwoText)))
}

// corruptFlateStream is a stream object that declares the Flate filter and holds
// bytes that are not Flate data.
const corruptFlateStream = "<< /Filter /FlateDecode /Length 10 >>\nstream\nNOTFLATE!!\nendstream"

// inflatingPDF builds a PDF of one page whose content has a small stored size and
// inflates to size bytes.
func inflatingPDF(t *testing.T, size int) []byte {
	t.Helper()
	var compressed bytes.Buffer
	w := zlib.NewWriter(&compressed)
	chunk := bytes.Repeat([]byte("A"), 1<<20)
	if _, err := w.Write([]byte("BT /F1 12 Tf 72 720 Td (")); err != nil {
		t.Fatal(err)
	}
	for written := 0; written < size; written += len(chunk) {
		if _, err := w.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.Write([]byte(") Tj ET")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	stream := fmt.Sprintf("<< /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream",
		compressed.Len(), compressed.String())
	return pdftest.Build(1,
		pdftest.Catalog(2), pdftest.Pages(4), pdftest.Helvetica(),
		pdftest.Page(2, 5, fontResources), stream)
}
