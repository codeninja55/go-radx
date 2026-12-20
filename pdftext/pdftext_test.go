package pdftext_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/giraffesyo/pdf/pdftest"

	"github.com/codeninja55/go-radx/pdftext"
)

func newExtractor(t *testing.T, opts ...pdftext.Option) *pdftext.Extractor {
	t.Helper()
	e, err := pdftext.New(opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = e.Close() })
	return e
}

func extract(t *testing.T, e *pdftext.Extractor, pdf []byte, opts ...pdftext.ExtractOption) *pdftext.Document {
	t.Helper()
	doc, err := e.Extract(t.Context(), bytes.NewReader(pdf), int64(len(pdf)), opts...)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	return doc
}

func requireReport(t *testing.T, doc *pdftext.Document) {
	t.Helper()
	want := []pdftext.Page{
		{Number: 1, Text: pageOneText, Status: pdftext.PageText},
		{Number: 2, Text: pageTwoText, Status: pdftext.PageText},
	}
	if len(doc.Pages) != len(want) {
		t.Fatalf("document has %d pages, want %d", len(doc.Pages), len(want))
	}
	for i, page := range doc.Pages {
		if page != want[i] {
			t.Errorf("page %d = %+v, want %+v", i+1, page, want[i])
		}
	}
}

func TestExtractReturnsTheTextOfEachPage(t *testing.T) {
	doc := extract(t, newExtractor(t), reportPDF())

	requireReport(t, doc)
	if !strings.HasPrefix(doc.Engine, "giraffesyo/pdf v") {
		t.Errorf("Engine = %q, want the name and version of the engine", doc.Engine)
	}
	if doc.Damaged {
		t.Error("Damaged is true for a document with no damage")
	}
}

func TestExtractReadsCompressedContent(t *testing.T) {
	pdf := twoPages(pdftest.Flate("", textStream(pageOneText)), pdftest.Flate("", textStream(pageTwoText)))

	requireReport(t, extract(t, newExtractor(t), pdf))
}

// A DICOM writer pads an Encapsulated Document of odd length with one NULL byte.
func TestExtractReadsADocumentFollowedByOneNULLByte(t *testing.T) {
	pdf := append(reportPDF(), 0x00)

	requireReport(t, extract(t, newExtractor(t), pdf))
}

func TestExtractSeparateDocumentsFromOneReader(t *testing.T) {
	// A caller can supply a section of a larger file as the document.
	first := twoPages(
		pdftest.Flate("", textStream(`Line \(one\)`+"\nLine two")),
		pdftest.Stream("", "0 0 100 100 re f"),
	)
	second := twoPages(
		pdftest.Stream("", textStream("Another document")),
		pdftest.Flate("", textStream("Last page")),
	)
	const prefix = "fixture header"
	data := bytes.Join([][]byte{[]byte(prefix), first, second}, nil)
	reader := bytes.NewReader(data)
	e := newExtractor(t)
	for _, tc := range []struct {
		name         string
		offset, size int
		want         []pdftext.Page
	}{
		{"compressed then graphics", len(prefix), len(first), []pdftext.Page{
			{Number: 1, Text: "Line (one)\nLine two", Status: pdftext.PageText},
			{Number: 2, Status: pdftext.PageNoText},
		}},
		{"plain then compressed", len(prefix) + len(first), len(second), []pdftext.Page{
			{Number: 1, Text: "Another document", Status: pdftext.PageText},
			{Number: 2, Text: "Last page", Status: pdftext.PageText},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			section := io.NewSectionReader(reader, int64(tc.offset), int64(tc.size))
			doc, err := e.Extract(t.Context(), section, section.Size())
			if err != nil {
				t.Fatal(err)
			}
			if doc.Damaged || !slices.Equal(doc.Pages, tc.want) {
				t.Errorf("damaged = %v, pages = %+v, want intact document with %+v", doc.Damaged, doc.Pages, tc.want)
			}
		})
	}
}

func TestEngineNameMatchesTheModuleFile(t *testing.T) {
	mod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	m := regexp.MustCompile(`github\.com/(giraffesyo/pdf) (v\S+)`).FindSubmatch(mod)
	if m == nil {
		t.Fatal("go.mod does not require the engine")
	}
	want := string(m[1]) + " " + string(m[2])
	if got := extract(t, newExtractor(t), reportPDF()).Engine; got != want {
		t.Errorf("Engine = %q, want %q from go.mod", got, want)
	}
}

func TestExtractReportsAPageWithoutText(t *testing.T) {
	pdf := twoPages(pdftest.Stream("", "0 0 100 100 re f"), pdftest.Stream("", textStream(pageTwoText)))

	doc := extract(t, newExtractor(t), pdf)

	if got, want := doc.Pages[0], (pdftext.Page{Number: 1, Status: pdftext.PageNoText}); got != want {
		t.Errorf("page 1 = %+v, want %+v", got, want)
	}
	if doc.Pages[1].Status != pdftext.PageText {
		t.Errorf("page 2 has the status %v, want text", doc.Pages[1].Status)
	}
}

func TestExtractReportsAPageThatTheEngineCannotRead(t *testing.T) {
	pdf := twoPages(pdftest.Stream("", textStream(pageOneText)), corruptFlateStream)

	doc := extract(t, newExtractor(t), pdf)

	if got, want := doc.Pages[0], (pdftext.Page{Number: 1, Text: pageOneText, Status: pdftext.PageText}); got != want {
		t.Errorf("page 1 = %+v, want %+v", got, want)
	}
	if got, want := doc.Pages[1], (pdftext.Page{Number: 2, Status: pdftext.PageUnreadable}); got != want {
		t.Errorf("page 2 = %+v, want %+v", got, want)
	}
}

func TestExtractReportsAPageWithTextAndAProblemAsPartial(t *testing.T) {
	pdf := pdftest.Build(1,
		pdftest.Catalog(2), pdftest.Pages(4), pdftest.Helvetica(),
		pdftest.PageContentsArray(2, fontResources, 5, 6),
		pdftest.Stream("", textStream(pageOneText)), corruptFlateStream)

	doc := extract(t, newExtractor(t), pdf)

	if got, want := doc.Pages[0], (pdftext.Page{Number: 1, Text: pageOneText, Status: pdftext.PagePartial}); got != want {
		t.Errorf("page 1 = %+v, want %+v", got, want)
	}
}

func TestExtractReportsDamageThatTheEngineReports(t *testing.T) {
	pdf := bytes.Replace(reportPDF(), []byte("0000000009 00000 n"), []byte("0000000123 00000 n"), 1)

	doc := extract(t, newExtractor(t), pdf)

	requireReport(t, doc)
	if !doc.Damaged {
		t.Error("Damaged is false for a document with a wrong cross-reference table")
	}
}

// startxrefPattern matches the last lines of the fixture: the startxref keyword,
// the offset of the cross-reference table, and the end marker.
var startxrefPattern = regexp.MustCompile(`startxref\n\d+\n%%EOF`)

// bare returns pdf with no line end after its end marker, in new memory.
func bare(pdf []byte) []byte { return bytes.Clone(bytes.TrimRight(pdf, "\r\n")) }

// A cut PDF can open: the engine rebuilds the cross-reference table with no
// report. The end marker is the one sign that is left.
func TestExtractReportsDamageWhenTheEndMarkerIsMissing(t *testing.T) {
	whole := reportPDF()
	tests := map[string][]byte{
		"cut before the end marker":             whole[:bytes.LastIndex(whole, []byte("%%EOF"))],
		"cut before the cross-reference table":  whole[:bytes.Index(whole, []byte("\nxref"))],
		"end marker before the last 1024 bytes": append(reportPDF(), bytes.Repeat([]byte{' '}, 1024)...),
		"marker text inside a comment":          bytes.Replace(whole, []byte("\n%%EOF"), []byte("\n% no %%EOF here"), 1),
		"no startxref before the marker":        startxrefPattern.ReplaceAll(whole, []byte("\n%%EOF")),
		"no number after startxref":             startxrefPattern.ReplaceAll(whole, []byte("startxref\n%%EOF")),
		"a number and no startxref":             startxrefPattern.ReplaceAll(whole, []byte("123\n%%EOF")),
		"startxref inside a longer word":        startxrefPattern.ReplaceAll(whole, []byte("notstartxref\n123\n%%EOF")),
		"startxref inside a comment":            startxrefPattern.ReplaceAll(whole, []byte("% note startxref 123 %%EOF")),
		"startxref before the bytes that are read": append(startxrefPattern.ReplaceAll(bare(whole),
			[]byte("startxref\n123"+strings.Repeat(" ", 80)+"\n%%EOF")), bytes.Repeat([]byte{' '}, 1019)...),
		"no space before the marker":     startxrefPattern.ReplaceAll(whole, []byte("startxref\n123%%EOF")),
		"no space after startxref":       startxrefPattern.ReplaceAll(whole, []byte("startxref123\n%%EOF")),
		"text between number and marker": startxrefPattern.ReplaceAll(whole, []byte("startxref\n123\nx\n%%EOF")),
	}
	bare := bytes.TrimRight(whole, "\r\n")
	tests["1020 bytes after the end marker"] = append(bare[:len(bare):len(bare)], bytes.Repeat([]byte{' '}, 1020)...)
	inWord := bytes.Replace(bare, []byte("\n%%EOF"), []byte("\nx%%EOF"), 1)
	tests["marker text inside a word that starts before the last 1024 bytes"] = append(
		inWord[:len(inWord):len(inWord)], bytes.Repeat([]byte{' '}, 1019)...)
	for name, pdf := range tests {
		t.Run(name, func(t *testing.T) {
			doc := extract(t, newExtractor(t), pdf)

			requireReport(t, doc)
			if !doc.Damaged {
				t.Error("Damaged is false for a document with no end marker in its last 1024 bytes")
			}
		})
	}
}

// A size that is larger than the data leaves the end of the document unread, so
// the end marker is not proven.
func TestExtractReportsDamageWhenTheSizeIsLargerThanTheData(t *testing.T) {
	report := reportPDF()

	doc, err := newExtractor(t).Extract(t.Context(), bytes.NewReader(report), int64(len(report))+1)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}

	requireReport(t, doc)
	if !doc.Damaged {
		t.Error("Damaged is false for a document that is shorter than its size")
	}
}

// The bytes that the module reads can begin at the startxref keyword. The line
// start before the keyword is then not known, so the end is not proven.
func TestExtractReportsDamageWhenTheReadBeginsAtStartxref(t *testing.T) {
	pdf := startxrefPattern.ReplaceAll(bare(reportPDF()), []byte("startxref"+strings.Repeat(" ", 60)+"123\n%%EOF"))
	keyword := bytes.Index(pdf, []byte("startxref"))
	pdf = append(pdf, bytes.Repeat([]byte{' '}, keyword+endMarkerRead-len(pdf))...)

	doc := extract(t, newExtractor(t), pdf)

	requireReport(t, doc)
	if !doc.Damaged {
		t.Error("Damaged is false for a document whose startxref line start is not read")
	}
}

func TestExtractAcceptsBytesAfterTheEndMarker(t *testing.T) {
	tests := map[string][]byte{
		"one NULL byte":                  append(reportPDF(), 0x00),
		"a NULL byte and no line end":    append(bytes.TrimRight(reportPDF(), "\r\n"), 0x00),
		"no line end":                    bytes.TrimRight(reportPDF(), "\r\n"),
		"CR LF line ends in the trailer": startxrefPattern.ReplaceAll(reportPDF(), []byte("startxref\r\n123\r\n%%EOF")),
		"spaces in the trailer":          startxrefPattern.ReplaceAll(reportPDF(), []byte("startxref  123 \n%%EOF")),
		"the trailer on one line":        startxrefPattern.ReplaceAll(reportPDF(), []byte("startxref 123 %%EOF")),
		"CR line ends in the trailer": bytes.Replace(startxrefPattern.ReplaceAll(reportPDF(),
			[]byte("startxref\r123\r%%EOF")), []byte("\nstartxref"), []byte("\rstartxref"), 1),
		"a DOS end-of-file byte":      append(bare(reportPDF()), 0x1A),
		"other bytes with no space":   append(bare(reportPDF()), "signature data"...),
		"the marker two times":        append(bare(reportPDF()), "%%EOF"...),
		"a CR before and a tab after": bytes.Replace(reportPDF(), []byte("\n%%EOF\n"), []byte("\r%%EOF\t"), 1),
		"a form feed after":           bytes.Replace(reportPDF(), []byte("\n%%EOF\n"), []byte("\n%%EOF\f"), 1),
		"a space after":               bytes.Replace(reportPDF(), []byte("\n%%EOF\n"), []byte("\n%%EOF "), 1),
		"1019 bytes after the end marker": append(
			bytes.TrimRight(reportPDF(), "\r\n"), bytes.Repeat([]byte{' '}, 1019)...),
		"a line end":             append(reportPDF(), '\r', '\n'),
		"1000 bytes of a signer": append(reportPDF(), bytes.Repeat([]byte{'x'}, 1000)...),
	}
	for name, pdf := range tests {
		t.Run(name, func(t *testing.T) {
			doc := extract(t, newExtractor(t), pdf)

			requireReport(t, doc)
			if doc.Damaged {
				t.Error("Damaged is true for a document with its end marker in the last 1024 bytes")
			}
		})
	}
}

func TestExtractOfInputThatIsNotAPDF(t *testing.T) {
	report := reportPDF()
	tests := []struct {
		name  string
		input []byte
	}{
		{"empty input", nil},
		{"text that is not a PDF", []byte("Findings: this input is plain text and not a PDF.")},
		{"PDF cut before its first object ends", report[:40]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newExtractor(t).Extract(t.Context(), bytes.NewReader(tt.input), int64(len(tt.input)))
			if !errors.Is(err, pdftext.ErrNotPDF) {
				t.Errorf("error = %v, want ErrNotPDF", err)
			}
			// An engine error can hold bytes of the document, in its text and in its
			// chain. The module returns its own error value and nothing of the engine.
			if err != pdftext.ErrNotPDF { //nolint:errorlint // the identity is the point
				t.Errorf("error = %#v, want the value ErrNotPDF with no cause", err)
			}
		})
	}
}

func TestExtractWithoutAReaderOrWithANegativeSize(t *testing.T) {
	e := newExtractor(t)
	if _, err := e.Extract(t.Context(), nil, 10); !errors.Is(err, pdftext.ErrNotPDF) {
		t.Errorf("no reader: error = %v, want ErrNotPDF", err)
	}
	if _, err := e.Extract(t.Context(), &failingReader{t: t}, -1); !errors.Is(err, pdftext.ErrNotPDF) {
		t.Errorf("negative size: error = %v, want ErrNotPDF", err)
	}
}

func TestErrorForADamagedDocumentHoldsNoDocumentText(t *testing.T) {
	report := reportPDF()
	cut := report[:bytes.Index(report, []byte("Findings"))+20]

	_, err := newExtractor(t).Extract(t.Context(), bytes.NewReader(cut), int64(len(cut)))

	if err == nil {
		t.Fatal("Extract of a cut document returned no error")
	}
	if strings.Contains(err.Error(), "Findings") {
		t.Errorf("error text holds text of the document: %v", err)
	}
}

// A read error of the caller is not a statement about the document.
func TestExtractReturnsTheReadErrorOfTheCaller(t *testing.T) {
	errRead := errors.New("synthetic read failure")
	report := reportPDF()

	_, err := newExtractor(t).Extract(t.Context(), errorReader{errRead}, int64(len(report)))

	if !errors.Is(err, errRead) || errors.Is(err, pdftext.ErrNotPDF) {
		t.Errorf("error = %v, want the read error and not ErrNotPDF", err)
	}
}

// The read of the end of the document, for the end marker, is a read of the
// caller's reader also.
func TestExtractReturnsTheReadErrorOfTheEndMarkerRead(t *testing.T) {
	errRead := errors.New("synthetic read failure")
	report := append(reportPDF(), bytes.Repeat([]byte{' '}, 500)...)
	r := &tailErrorReader{r: bytes.NewReader(report), size: int64(len(report)), err: errRead}

	doc, err := newExtractor(t).Extract(t.Context(), r, r.size)

	if !errors.Is(err, errRead) || doc != nil {
		t.Errorf("Extract = %v, %v, want no document and the read error", doc, err)
	}
}

// endMarkerRead is the size of the read for the end marker: the window of 1024
// bytes and the 64 bytes before it.
const endMarkerRead = 1024 + 64

// tailErrorReader fails the one read for the end marker. When it has a cancel function,
// it calls it and then reads.
type tailErrorReader struct {
	r      *bytes.Reader
	size   int64
	err    error
	cancel context.CancelFunc
}

func (r *tailErrorReader) ReadAt(p []byte, off int64) (int, error) {
	if len(p) == endMarkerRead && off == r.size-endMarkerRead {
		if r.cancel == nil {
			return 0, r.err
		}
		r.cancel()
	}
	return r.r.ReadAt(p, off)
}

func TestExtractReturnsTheErrorOfAContextThatEndsDuringTheEndMarkerRead(t *testing.T) {
	report := append(reportPDF(), bytes.Repeat([]byte{' '}, 500)...)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &tailErrorReader{r: bytes.NewReader(report), size: int64(len(report)), cancel: cancel}

	doc, err := newExtractor(t).Extract(ctx, r, r.size)

	if !errors.Is(err, context.Canceled) || doc != nil {
		t.Errorf("Extract = %v, %v, want no document and context.Canceled", doc, err)
	}
}

type errorReader struct{ err error }

func (r errorReader) ReadAt([]byte, int64) (int, error) { return 0, r.err }

// The engine marks the 256th problem of a page as a limit of its warning list. The
// text of the page is not cut, so the page is partial and the call does not fail.
func TestExtractKeepsAPageWithManyProblems(t *testing.T) {
	objs := []string{pdftest.Catalog(2), pdftest.Pages(4), pdftest.Helvetica()}
	ids := []int{5}
	streams := []string{pdftest.Stream("", textStream(pageOneText))}
	for i := range 300 {
		ids = append(ids, 6+i)
		streams = append(streams, corruptFlateStream)
	}
	objs = append(objs, pdftest.PageContentsArray(2, fontResources, ids...))
	pdf := pdftest.Build(1, append(objs, streams...)...)

	doc := extract(t, newExtractor(t), pdf)

	if got, want := doc.Pages[0], (pdftext.Page{Number: 1, Text: pageOneText, Status: pdftext.PagePartial}); got != want {
		t.Errorf("page 1 = %+v, want %+v", got, want)
	}
}

// The engine stops the record of images after 10,000 on one page and reads the text
// on. A page of scanner tiles is not a failed document.
func TestExtractKeepsAPageWithManyImages(t *testing.T) {
	content := strings.Repeat("BI /W 1 /H 1 /BPC 8 /CS /G ID x EI\n", 10001) + textStream(pageTwoText)
	pdf := pdftest.Build(1,
		pdftest.Catalog(2), pdftest.Pages(4), pdftest.Helvetica(),
		pdftest.Page(2, 5, fontResources), pdftest.Stream("", content))

	doc := extract(t, newExtractor(t), pdf)

	if got, want := doc.Pages[0], (pdftext.Page{Number: 1, Text: pageTwoText, Status: pdftext.PagePartial}); got != want {
		t.Errorf("page 1 = %+v, want %+v", got, want)
	}
}

// The engine has a limit for the size of the page list. It applies before the page
// limit of the module can.
func TestExtractOfAPageListAboveTheEngineLimit(t *testing.T) {
	kids := strings.Repeat("4 0 R ", 50000)
	pdf := pdftest.Build(1,
		pdftest.Catalog(2), "<< /Type /Pages /Kids ["+kids+"] /Count 50000 >>", pdftest.Helvetica(),
		pdftest.Page(2, 5, fontResources), pdftest.Stream("", textStream(pageTwoText)))

	_, err := newExtractor(t).Extract(t.Context(), bytes.NewReader(pdf), int64(len(pdf)))

	if !errors.Is(err, pdftext.ErrLimitExceeded) {
		t.Errorf("error = %v, want ErrLimitExceeded", err)
	}
}

func encryptedPDF(spec pdftest.EncryptSpec) []byte {
	return pdftest.BuildEncrypted(1, spec,
		pdftest.Catalog(2), pdftest.Pages(4), pdftest.Helvetica(),
		pdftest.Page(2, 5, fontResources), pdftest.Stream("", textStream(pageTwoText)))
}

func TestExtractOfAnEncryptedPDF(t *testing.T) {
	const password = "synthetic-user-password"
	user := encryptedPDF(pdftest.EncryptSpec{R: 3, UserPassword: password, OwnerPassword: "owner"})
	tests := []struct {
		name string
		pdf  []byte
		opts []pdftext.ExtractOption
		want error
	}{
		{"owner password only, RC4", encryptedPDF(pdftest.EncryptSpec{R: 3, OwnerPassword: "owner"}), nil, nil},
		{"owner password only, AES-128", encryptedPDF(pdftest.EncryptSpec{R: 4, AES: true, OwnerPassword: "owner"}), nil, nil},
		{"user password, none given", user, nil, pdftext.ErrPasswordRequired},
		{"user password, correct one given", user, []pdftext.ExtractOption{pdftext.WithPassword(password)}, nil},
		{"user password, wrong one given", user, []pdftext.ExtractOption{pdftext.WithPassword("not-the-password")}, pdftext.ErrWrongPassword},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc, err := newExtractor(t).Extract(t.Context(), bytes.NewReader(tt.pdf), int64(len(tt.pdf)), tt.opts...)
			if tt.want != nil {
				if !errors.Is(err, tt.want) {
					t.Fatalf("error = %v, want %v", err, tt.want)
				}
				if strings.Contains(err.Error(), "password\"") || strings.Contains(err.Error(), "not-the-password") {
					t.Errorf("error text holds the password: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Extract: %v", err)
			}
			if len(doc.Pages) != 1 || doc.Pages[0].Text != pageTwoText {
				t.Errorf("pages = %+v, want one page with the fixture text", doc.Pages)
			}
		})
	}
}

func TestExtractEnforcesItsLimits(t *testing.T) {
	report := reportPDF()
	tests := []struct {
		name string
		opt  pdftext.Option
	}{
		{"document size", pdftext.WithMaxDocumentSize(int64(len(report)) - 1)},
		{"page count", pdftext.WithMaxPages(1)},
		{"text size", pdftext.WithMaxTextSize(len(pageOneText) + len(pageTwoText) - 1)},
		{"time", pdftext.WithTimeout(time.Nanosecond)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newExtractor(t, tt.opt)

			_, err := e.Extract(context.Background(), bytes.NewReader(report), int64(len(report)))

			if !errors.Is(err, pdftext.ErrLimitExceeded) {
				t.Errorf("error = %v, want ErrLimitExceeded", err)
			}
		})
	}
}

func TestExtractStopsContentThatInflatesPastTheDefault(t *testing.T) {
	bomb := inflatingPDF(t, int(pdftext.DefaultMaxStreamSize)+1<<20)

	_, err := newExtractor(t).Extract(t.Context(), bytes.NewReader(bomb), int64(len(bomb)))

	if !errors.Is(err, pdftext.ErrLimitExceeded) {
		t.Errorf("error = %v, want ErrLimitExceeded", err)
	}
	inside := inflatingPDF(t, 1<<20)
	if doc := extract(t, newExtractor(t), inside); doc.Pages[0].Text != pageTwoText {
		t.Errorf("content below the limit: page text = %q, want the fixture text", doc.Pages[0].Text)
	}
}

func TestExtractAcceptsADocumentAtItsLimits(t *testing.T) {
	report := reportPDF()
	e := newExtractor(t,
		pdftext.WithMaxDocumentSize(int64(len(report))),
		pdftext.WithMaxPages(2),
		pdftext.WithMaxTextSize(len(pageOneText)+len(pageTwoText)))

	requireReport(t, extract(t, e, report))
}

func TestNewRejectsALimitThatIsNotPositive(t *testing.T) {
	for _, opt := range []pdftext.Option{
		pdftext.WithMaxDocumentSize(0), pdftext.WithMaxPages(0), pdftext.WithMaxTextSize(-1), pdftext.WithTimeout(0),
		pdftext.WithMaxStreamSize(0),
	} {
		if _, err := pdftext.New(opt); err == nil {
			t.Error("New accepted a limit that is not larger than zero")
		}
	}
}

// The content of the page has a stored size of a few KiB and inflates past the
// limit for one decoded stream.
func TestExtractStopsContentThatInflates(t *testing.T) {
	e := newExtractor(t, pdftext.WithMaxStreamSize(1<<20))
	bomb := inflatingPDF(t, 2<<20)
	if len(bomb) > 16<<10 {
		t.Fatalf("the fixture has %d bytes, want a small stored size", len(bomb))
	}

	_, err := e.Extract(t.Context(), bytes.NewReader(bomb), int64(len(bomb)))

	if !errors.Is(err, pdftext.ErrLimitExceeded) {
		t.Errorf("error = %v, want ErrLimitExceeded", err)
	}
	requireReport(t, extract(t, e, reportPDF()))
}

func TestExtractReturnsTheErrorOfAContextThatIsDone(t *testing.T) {
	e := newExtractor(t)
	report := reportPDF()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := e.Extract(ctx, &failingReader{t: t}, int64(len(report)))

	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	requireReport(t, extract(t, e, report))
}

// cancellingReader ends the context of the call when the engine starts to read.
type cancellingReader struct {
	*bytes.Reader
	cancel context.CancelFunc
}

func (r *cancellingReader) ReadAt(p []byte, off int64) (int, error) {
	r.cancel()
	return r.Reader.ReadAt(p, off)
}

func TestExtractReturnsTheErrorOfAContextThatEndsDuringTheCall(t *testing.T) {
	e := newExtractor(t)
	report := reportPDF()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	doc, err := e.Extract(ctx, &cancellingReader{Reader: bytes.NewReader(report), cancel: cancel}, int64(len(report)))

	if !errors.Is(err, context.Canceled) || doc != nil {
		t.Errorf("document %v and error %v, want no document and context.Canceled", doc, err)
	}
	if errors.Is(err, pdftext.ErrNotPDF) {
		t.Errorf("error %v matches ErrNotPDF, want the error of the context only", err)
	}
	requireReport(t, extract(t, e, report))
}

// lateContext ends when the document is read, and the engine cannot see it: its
// Done channel is never closed. It stands for a context that ends after the last
// check of the engine.
type lateContext struct {
	context.Context
	ended atomic.Bool
}

func (c *lateContext) Done() <-chan struct{} { return nil }

func (c *lateContext) Err() error {
	if c.ended.Load() {
		return context.Canceled
	}
	return nil
}

func TestExtractReturnsNoDocumentWhenTheContextEndedBeforeTheResult(t *testing.T) {
	report := reportPDF()
	ctx := &lateContext{Context: t.Context()}
	reader := &cancellingReader{Reader: bytes.NewReader(report), cancel: func() { ctx.ended.Store(true) }}

	doc, err := newExtractor(t).Extract(ctx, reader, int64(len(report)))

	if !errors.Is(err, context.Canceled) || doc != nil {
		t.Errorf("document %v and error %v, want no document and context.Canceled", doc, err)
	}
}

// A reader has no context, so a read can block. The module does not start the read
// of the end of the document for a call whose context ended.
func TestExtractDoesNotReadTheEndAfterTheContextEnded(t *testing.T) {
	report := append(reportPDF(), bytes.Repeat([]byte{' '}, 500)...)
	ctx := &lateContext{Context: t.Context()}
	reader := &endReadReader{t: t, r: bytes.NewReader(report), size: int64(len(report)), ctx: ctx}

	doc, err := newExtractor(t).Extract(ctx, reader, int64(len(report)))

	if !errors.Is(err, context.Canceled) || doc != nil {
		t.Errorf("document %v and error %v, want no document and context.Canceled", doc, err)
	}
}

// endReadReader ends its context at the first read. It fails the test when the read
// for the end marker comes after that.
type endReadReader struct {
	t    *testing.T
	r    *bytes.Reader
	size int64
	ctx  *lateContext
}

func (r *endReadReader) ReadAt(p []byte, off int64) (int, error) {
	if r.ctx.ended.Load() && len(p) == endMarkerRead && off == r.size-endMarkerRead {
		r.t.Error("the end of the document was read after the context ended")
	}
	r.ctx.ended.Store(true)
	return r.r.ReadAt(p, off)
}

// A deadline of the caller that is earlier than the time limit is the error of the
// context and not a limit of the module.
func TestExtractReturnsTheDeadlineOfTheCaller(t *testing.T) {
	report := reportPDF()
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()

	_, err := newExtractor(t).Extract(ctx, bytes.NewReader(report), int64(len(report)))

	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, pdftext.ErrLimitExceeded) {
		t.Errorf("error = %v, want context.DeadlineExceeded and not ErrLimitExceeded", err)
	}
}

// failingReader fails the test when the engine reads the document.
type failingReader struct{ t *testing.T }

func (r *failingReader) ReadAt([]byte, int64) (int, error) {
	r.t.Error("the document was read")
	return 0, errors.New("read not expected")
}

func TestExtractDoesNotOpenADocumentAboveTheSizeLimit(t *testing.T) {
	e := newExtractor(t, pdftext.WithMaxDocumentSize(10))

	_, err := e.Extract(t.Context(), &failingReader{t: t}, 11)

	if !errors.Is(err, pdftext.ErrLimitExceeded) {
		t.Errorf("error = %v, want ErrLimitExceeded", err)
	}
}

func TestExtractFromTwoGoroutines(t *testing.T) {
	e := newExtractor(t)
	first := reportPDF()
	second := twoPages(pdftest.Stream("", textStream(pageTwoText)), pdftest.Stream("", textStream(pageOneText)))

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			doc, err := e.Extract(t.Context(), bytes.NewReader(first), int64(len(first)))
			if err != nil || doc.Pages[0].Text != pageOneText {
				t.Errorf("first document: pages %+v, error %v", doc, err)
			}
		})
		wg.Go(func() {
			doc, err := e.Extract(t.Context(), bytes.NewReader(second), int64(len(second)))
			if err != nil || doc.Pages[0].Text != pageTwoText {
				t.Errorf("second document: pages %+v, error %v", doc, err)
			}
		})
	}
	wg.Wait()
}

func TestExtractAfterClose(t *testing.T) {
	e := newExtractor(t)
	report := reportPDF()
	if err := e.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	_, err := e.Extract(t.Context(), bytes.NewReader(report), int64(len(report)))

	if !errors.Is(err, pdftext.ErrClosed) {
		t.Errorf("error = %v, want ErrClosed", err)
	}
}
