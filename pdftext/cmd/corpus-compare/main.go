// Command corpus-compare runs pdftext on each PDF in a directory and compares the
// text with the text that Poppler pdftotext gives for the same file.
//
// Run it before a version change of the engine, on the same directory with the old
// and the new version, and compare the two summaries. pdftotext is a second opinion
// and not the truth. The command prints counts only, and no text of a document.
//
// Usage:
//
//	go run ./cmd/corpus-compare <directory>
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/codeninja55/go-radx/pdftext"
)

// minReferenceWords is the smallest reference text that takes part in the word
// agreement. A shorter text makes the ratio unstable.
const minReferenceWords = 20

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: corpus-compare <directory>")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(dir string) error {
	files, err := filepath.Glob(filepath.Join(dir, "*.pdf"))
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("no PDF in %s", dir)
	}
	reference, lookErr := exec.LookPath("pdftotext")
	extractor, err := pdftext.New()
	if err != nil {
		return err
	}
	defer func() { _ = extractor.Close() }()

	var (
		failures   = map[string]int{}
		statuses   = map[pdftext.PageStatus]int{}
		damaged    int
		compared   int
		agreement  float64
		emptyVsRef int
	)
	start := time.Now()
	for _, file := range files {
		data, err := os.ReadFile(file) // #nosec G304 G703 -- the operator names the directory
		if err != nil {
			return err
		}
		doc, err := extractor.Extract(context.Background(), bytes.NewReader(data), int64(len(data)))
		if err != nil {
			failures[errorKind(err)]++
			continue
		}
		if doc.Damaged {
			damaged++
		}
		var text strings.Builder
		for _, page := range doc.Pages {
			statuses[page.Status]++
			text.WriteString(page.Text)
			text.WriteByte('\n')
		}
		if lookErr != nil {
			continue
		}
		want := referenceWords(reference, file)
		if len(want) < minReferenceWords {
			continue
		}
		got := wordCounts(text.String())
		if len(got) == 0 {
			emptyVsRef++
		}
		compared++
		agreement += dice(got, want)
	}

	fmt.Printf("engine: %s\n", engineOf(extractor))
	fmt.Printf("files: %d in %s\n", len(files), time.Since(start).Round(time.Millisecond))
	for _, kind := range []string{"not a PDF", "password", "limit", "engine", "other"} {
		fmt.Printf("failed, %s: %d\n", kind, failures[kind])
	}
	fmt.Printf("documents with reported damage: %d\n", damaged)
	for _, status := range []pdftext.PageStatus{
		pdftext.PageText, pdftext.PagePartial, pdftext.PageNoText, pdftext.PageUnreadable,
	} {
		fmt.Printf("pages, %s: %d\n", status, statuses[status])
	}
	if lookErr != nil {
		fmt.Println("pdftotext is not installed: no comparison")
		return nil
	}
	fmt.Printf("files compared with pdftotext: %d\n", compared)
	if compared > 0 {
		fmt.Printf("mean word agreement: %.3f\n", agreement/float64(compared))
	}
	fmt.Printf("no text where pdftotext has text: %d\n", emptyVsRef)
	return nil
}

func errorKind(err error) string {
	switch {
	case errors.Is(err, pdftext.ErrNotPDF):
		return "not a PDF"
	case errors.Is(err, pdftext.ErrPasswordRequired), errors.Is(err, pdftext.ErrWrongPassword):
		return "password"
	case errors.Is(err, pdftext.ErrLimitExceeded):
		return "limit"
	case errors.Is(err, pdftext.ErrEngine):
		return "engine"
	default:
		return "other"
	}
}

// engineOf reads the engine name from the result of a document that has no page
// content.
func engineOf(e *pdftext.Extractor) string {
	const empty = "%PDF-1.4\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n" +
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n" +
		"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 10 10] >>\nendobj\n" +
		"trailer\n<< /Root 1 0 R >>\n%%EOF\n"
	doc, err := e.Extract(context.Background(), strings.NewReader(empty), int64(len(empty)))
	if err != nil {
		return "unknown"
	}
	return doc.Engine
}

func referenceWords(pdftotext, file string) map[string]int {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The program is found on PATH and the file comes from the operator.
	out, err := exec.CommandContext(ctx, pdftotext, "-q", file, "-").Output() // #nosec G204 G702
	if err != nil {
		return nil
	}
	return wordCounts(string(out))
}

func wordCounts(text string) map[string]int {
	counts := map[string]int{}
	for word := range strings.FieldsSeq(strings.ToLower(text)) {
		counts[word]++
	}
	return counts
}

// dice returns the Sørensen-Dice agreement of two word multisets.
func dice(a, b map[string]int) float64 {
	var common, total int
	for word, n := range a {
		common += min(n, b[word])
		total += n
	}
	for _, n := range b {
		total += n
	}
	if total == 0 {
		return 1
	}
	return 2 * float64(common) / float64(total)
}
