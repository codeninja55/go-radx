// Package pdftext extracts the text of a PDF document, page by page, with limits on
// the resources that the document can use.
//
// The package is made for untrusted input, such as the document of a DICOM
// Encapsulated PDF instance. It does not log, and its errors hold no text of the
// document. Extracted text can hold protected health information.
//
// The package does not run character recognition. A page that is a scan has the
// status PageNoText. The same status applies to a blank page, to a page whose text
// is drawn as outlines, and to a page whose characters the engine cannot decode and
// drops with no report. The status PageText means that the engine reported no
// problem. It does not prove that the text equals the printed page.
//
// The text is in the reading order that the engine works out from the positions of
// the characters. It includes the text that annotations paint on the page, such as
// a filled form field. It can include text that a viewer does not show.
//
// Stability: experimental. Pre-1.0; the API may change between v0.x releases.
package pdftext

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/giraffesyo/pdf"
)

// engineName is the name and version of the engine. A test compares it with go.mod.
const engineName = "giraffesyo/pdf v0.10.0"

// Default limits of an Extractor.
const (
	DefaultMaxDocumentSize int64 = 64 << 20
	DefaultMaxPages              = 2000
	DefaultMaxTextSize           = 16 << 20
	DefaultTimeout               = 60 * time.Second
)

// Errors of the package. Match them with errors.Is.
var (
	// ErrNotPDF means the engine cannot read the input as a PDF.
	ErrNotPDF = errors.New("pdftext: input is not a readable PDF")
	// ErrPasswordRequired means the document needs a user password and the call
	// gave none.
	ErrPasswordRequired = errors.New("pdftext: document needs a password")
	// ErrWrongPassword means the given password does not open the document.
	ErrWrongPassword = errors.New("pdftext: password does not open the document")
	// ErrLimitExceeded means the document exceeds a limit of the Extractor or of
	// the engine.
	ErrLimitExceeded = errors.New("pdftext: limit exceeded")
	// ErrEngine means a failure of the engine that is not one of the other errors.
	ErrEngine = errors.New("pdftext: engine failure")
	// ErrClosed means the Extractor is closed.
	ErrClosed = errors.New("pdftext: extractor is closed")
)

var (
	errDocumentSize = fmt.Errorf("%w: document size", ErrLimitExceeded)
	errPageCount    = fmt.Errorf("%w: page count", ErrLimitExceeded)
	errTextSize     = fmt.Errorf("%w: extracted text size", ErrLimitExceeded)
	errTime         = fmt.Errorf("%w: time", ErrLimitExceeded)
	errEngineLimit  = fmt.Errorf("%w: decoded content of a page", ErrLimitExceeded)
)

// PageStatus tells how reliable the text of a page is.
type PageStatus int

const (
	// PageText means the page has text and the engine reported no problem.
	PageText PageStatus = iota + 1
	// PagePartial means the page has text, and the engine reported a problem or
	// the text held characters with no reliable value.
	PagePartial
	// PageNoText means the engine returned no text and no problem for the page.
	PageNoText
	// PageUnreadable means the engine reported a problem and returned no text.
	PageUnreadable
)

func (s PageStatus) String() string {
	switch s {
	case PageText:
		return "text"
	case PagePartial:
		return "partial"
	case PageNoText:
		return "no text"
	case PageUnreadable:
		return "unreadable"
	default:
		return "unknown"
	}
}

// Page is the result for one page.
type Page struct {
	// Number is the page number. The first page is 1.
	Number int
	// Text is the text of the page. Lines are separated by LF.
	Text string
	// Status tells how reliable Text is.
	Status PageStatus
	// UnmappedChars counts the characters with no reliable value: each control
	// character other than LF and TAB that was removed from Text, and each U+FFFD
	// in Text.
	UnmappedChars int
}

// Document is the result for one PDF.
type Document struct {
	// Pages holds one result for each page, in page order.
	Pages []Page
	// Engine is the name and version of the engine, for an audit record.
	Engine string
	// Repaired is true when the engine found damage in the structure of the
	// document and read the document in spite of it.
	Repaired bool
}

// Option configures an Extractor.
type Option func(*Extractor)

// WithMaxDocumentSize sets the largest input size in bytes.
func WithMaxDocumentSize(n int64) Option { return func(e *Extractor) { e.maxDocumentSize = n } }

// WithMaxPages sets the largest number of pages of one document.
func WithMaxPages(n int) Option { return func(e *Extractor) { e.maxPages = n } }

// WithMaxTextSize sets the largest size in bytes of the text of one document.
func WithMaxTextSize(n int) Option { return func(e *Extractor) { e.maxTextSize = n } }

// WithTimeout sets the largest time of one call. An earlier deadline of the context
// of the call applies first.
func WithTimeout(d time.Duration) Option { return func(e *Extractor) { e.timeout = d } }

// ExtractOption configures one call of Extract.
type ExtractOption func(*extractConfig)

type extractConfig struct {
	password    string
	hasPassword bool
}

// WithPassword gives the user password of an encrypted document. The password is
// not stored and is not put in an error.
func WithPassword(password string) ExtractOption {
	return func(c *extractConfig) { c.password, c.hasPassword = password, true }
}

// Extractor extracts the text of PDF documents. It holds no state of a document,
// and it is safe for concurrent use.
type Extractor struct {
	maxDocumentSize int64
	maxPages        int
	maxTextSize     int
	timeout         time.Duration
	closed          atomic.Bool
}

// New returns an Extractor. Each limit that has no option gets its default.
func New(opts ...Option) (*Extractor, error) {
	e := &Extractor{
		maxDocumentSize: DefaultMaxDocumentSize,
		maxPages:        DefaultMaxPages,
		maxTextSize:     DefaultMaxTextSize,
		timeout:         DefaultTimeout,
	}
	for _, opt := range opts {
		opt(e)
	}
	if e.maxDocumentSize <= 0 || e.maxPages <= 0 || e.maxTextSize <= 0 || e.timeout <= 0 {
		return nil, errors.New("pdftext: a limit must be larger than zero")
	}
	return e, nil
}

// Close marks the Extractor as closed. A later call of Extract returns ErrClosed.
func (e *Extractor) Close() error {
	e.closed.Store(true)
	return nil
}

// Extract returns the text of each page of the PDF in r. The size is the number of
// bytes of the PDF.
//
// The call returns the error of the context when the context ends. It returns an
// error that matches ErrLimitExceeded when the document exceeds a limit, and it
// then returns no part of the document. A page that the engine cannot read does
// not fail the call: the page has the status PageUnreadable.
func (e *Extractor) Extract(
	ctx context.Context, r io.ReaderAt, size int64, opts ...ExtractOption,
) (doc *Document, err error) {
	if e.closed.Load() {
		return nil, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r == nil || size <= 0 {
		return nil, ErrNotPDF
	}
	if size > e.maxDocumentSize {
		return nil, errDocumentSize
	}
	var cfg extractConfig
	for _, opt := range opts {
		opt(&cfg)
	}

	// The engine parses untrusted bytes. A panic in it must not stop the caller.
	defer func() {
		if recover() != nil {
			doc, err = nil, ErrEngine
		}
	}()

	start := time.Now()
	limited, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()

	result := &Document{Engine: engineName}
	textSize := 0
	parsed, err := pdf.ExtractPages(limited, r, size, pdf.Options{
		Password: cfg.password,
		// One page at a time, so the memory of a call does not grow with the
		// number of processors.
		Concurrency: 1,
	}, func(p pdf.Page) error {
		if p.Number > e.maxPages {
			return errPageCount
		}
		if hasLimitWarning(p.Warnings) {
			return errEngineLimit
		}
		page := newPage(p)
		textSize += len(page.Text)
		if textSize > e.maxTextSize {
			return errTextSize
		}
		result.Pages = append(result.Pages, page)
		return nil
	})
	timedOut := ctx.Err() == nil && time.Since(start) >= e.timeout
	if err != nil {
		return nil, e.mapError(ctx, err, timedOut, cfg.hasPassword)
	}
	if timedOut {
		return nil, errTime
	}
	for _, w := range parsed.Warnings {
		if w.Page != 0 {
			continue
		}
		if isLimitWarning(w) {
			return nil, errEngineLimit
		}
		result.Repaired = true
	}
	return result, nil
}

func (e *Extractor) mapError(ctx context.Context, err error, timedOut, hasPassword bool) error {
	switch {
	case errors.Is(err, ErrLimitExceeded):
		return err
	case ctx.Err() != nil:
		return ctx.Err()
	case timedOut, errors.Is(err, context.DeadlineExceeded):
		return errTime
	case errors.Is(err, pdf.ErrPasswordRequired):
		// The engine has one error for a missing and for a wrong password.
		if hasPassword {
			return ErrWrongPassword
		}
		return ErrPasswordRequired
	case errors.Is(err, pdf.ErrFIPSUnsupported):
		return &engineError{kind: ErrEngine, cause: err}
	default:
		return &engineError{kind: ErrNotPDF, cause: err}
	}
}

// engineError hides the text of an engine error, which can hold bytes of the
// document. The cause stays reachable through errors.Is and errors.As.
type engineError struct {
	kind  error
	cause error
}

func (e *engineError) Error() string   { return e.kind.Error() }
func (e *engineError) Unwrap() []error { return []error{e.kind, e.cause} }

func newPage(p pdf.Page) Page {
	text, unmapped := cleanText(p.Text())
	hasText := strings.TrimSpace(text) != ""
	hasProblem := len(p.Warnings) > 0 || unmapped > 0
	page := Page{Number: p.Number, Text: text, UnmappedChars: unmapped}
	switch {
	case hasText && hasProblem:
		page.Status = PagePartial
	case hasText:
		page.Status = PageText
	case hasProblem:
		page.Status = PageUnreadable
	default:
		page.Status = PageNoText
	}
	return page
}

// cleanText makes LF the one line end, removes each control character other than LF
// and TAB, and returns the count of removed characters plus the U+FFFD characters
// that stay in the text.
func cleanText(s string) (string, int) {
	s = strings.ToValidUTF8(s, "�")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	count := strings.Count(s, "�")
	if !strings.ContainsFunc(s, isRemoved) {
		return s, count
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if isRemoved(r) {
			count++
			continue
		}
		b.WriteRune(r)
	}
	return b.String(), count
}

func isRemoved(r rune) bool {
	return unicode.IsControl(r) && r != '\n' && r != '\t'
}

func hasLimitWarning(warnings []pdf.Warning) bool {
	return slices.ContainsFunc(warnings, isLimitWarning)
}

func isLimitWarning(w pdf.Warning) bool {
	return w.Code == pdf.WarningStreamLimit || w.Code == pdf.WarningWorkLimit
}
