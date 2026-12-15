# Design

## Context

PS3.5 section 6.2 requires an even value length. A value with VR OB that has an odd length gets one NULL pad byte. PS3.3
C.24.2 (edition 2026e) defines Encapsulated Document Length `(0042,0015)` as Type 3: if present, it "shall be equal to
the Value Length if even, or one less than the Value Length if odd". Without it, a reader cannot tell if the last byte
is part of the document.

The library reads the value as stored. Two tests in `dicom/encapsulated_document_test.go` show this: with the length
element, a caller can trim the value to the document; without it, the value keeps the pad byte.

The root module has no PDF dependency. The repository has one nested module, `cmd/radx`. It refers to the root module
with a placeholder version and a `replace` line, which works for a binary and does not work for a library that other
modules import.

### Evidence for the engine

Two engines were run on generated files. No file holds real patient data.

| Check | `ledongthuc/pdf` (pure Go) | `go-pdfium` v1.21.6 (PDFium as WebAssembly) |
|---|---|---|
| Builds with `CGO_ENABLED=0` | yes | yes |
| Licence of the Go module | BSD-3-Clause | MIT |
| `govulncheck` on the probe | 2 advisories in `x/text` v0.34.0, not called | none |
| Two lines on one page | joined with no separator | kept |
| Table cells on one line | joined with no space | separated by a space |
| PDF plus one NULL pad byte | rejected: "missing %%EOF" | read |
| Font with no Unicode map | wrong characters, no flag | wrong characters, each one flagged |
| Owner password only | read | read |
| User password, none given | error | error |
| 1.8 MB file that inflates to 512 MiB | about 19 GiB resident, stopped by hand | error in 0.5 s under a 512 MiB limit |
| Same instance after that error | not applicable | reads the next PDF |
| Deadline during a long parse | no cancellation | stops the call and closes the engine |

The `ledongthuc/pdf` figures come from `Page.Content`, with the lines rebuilt from the Y position, and from
`GetPlainText` for the first two rows.

Not checked: AES-256 encryption (the generator on the test machine cannot write it), real clinical PDFs, the time of the
per-character flag on a page with many characters, and memory on Linux.

## Goals / Non-Goals

Goals:

- A caller gets the document bytes with one call and knows if they are exact.
- A caller gets the text of each page, and knows which pages and characters have no reliable text.
- Hostile input cannot use unbounded memory or time.
- A user of `dicom` gets no new dependency.

Non-Goals:

- OCR. A scanned page reports "no text".
- Layout structures such as tables and columns. The text is in the reading order that the engine reports, which is
  heuristic.
- Repair of a damaged PDF.

## Decisions

Decisions 1 to 7 match the open questions of the proposal. Each one is a recommendation until the maintainer confirms
it.

### 1. PDFium as WebAssembly is the engine

The evidence table gives the reasons. The two that decide are the memory limit and the per-character flag for a missing
Unicode map. The repository rules keep resource limits hard and forbid a guessed value. `ledongthuc/pdf` meets neither.

The cost is real: about 340 MB resident for each engine, about 1.2 s to start, 6 MB of WebAssembly in the binary.
`govulncheck` reads the Go wrapper only. It does not see the PDFium code in the WebAssembly file. The PDFium revision in
that file, and the notices of the libraries inside it, were not found in the module. The wrapper states that PDFium has
the Apache License 2.0.

The API hides the engine. A later change can replace it.

Alternative: `ledongthuc/pdf` with a wrapper that limits the input. Rejected: the library inflates a stream without a
limit that the caller can set, and it has no flag for a missing Unicode map.

Alternative: PDFium through cgo. Rejected: the library builds without cgo by default.

### 2. A separate module at `pdftext/`

The module path is `github.com/codeninja55/go-radx/pdftext`. It imports nothing from the root module, so it needs no
`replace` line and no version of the root module. It takes an `io.ReaderAt` and a size. A caller joins the two parts:

```go
doc, err := ds.EncapsulatedDocument()
// ...
text, err := extractor.Extract(ctx, bytes.NewReader(doc.Bytes), int64(len(doc.Bytes)))
```

The first tag is `pdftext/v0.1.0`. The module has its own version line, and `docs/development/versioning.md` gets the
rule.

Alternative: a package in the root module. Rejected: every user of the root module would get `wazero` and a newer
`x/text` and `x/sys` in the module graph.

### 3. The module stays out of `go.work`

A workspace selects one version of each dependency for all its modules. With `pdftext` in the workspace, the root CI job
that builds through the workspace would use `x/text` v0.44.0 and `x/sys` v0.49.0, and not the versions in the root
`go.mod`. The module gets its own CI job with `GOWORK=off`, the same way as `cmd/radx`.

### 4. A character with no Unicode mapping becomes U+FFFD

The engine flags each such character. The page text holds U+FFFD REPLACEMENT CHARACTER in its place, the page reports
the count, and the page status is "partial". The caller sees how much of the page is not reliable and decides what to
do.

Alternative: return no text for the page. Rejected: one unmapped symbol would remove a page of good text.

Alternative: return what the engine produced. Rejected: that is a guessed value.

### 5. A length that disagrees is reported, not repaired

`EncapsulatedDocument` returns a state with three values:

- `LengthMatches`: the length element is present and equals the value length, or the value length less one. The bytes
  are trimmed to that length. They are exact.
- `LengthAbsent`: the length element is absent. The bytes are the value as stored. The last byte can be a pad byte.
- `LengthDisagrees`: the length element is present and has another value, or cannot be read as one integer. The bytes
  are the value as stored.

The method returns a `*ValueError` only when Encapsulated Document is absent or its value cannot be loaded. It does not
check the MIME type. It does not copy or change the stored value.

### 6. A user password is an option of one call

`Extract` accepts an option that gives the password. Without it, a PDF that needs a user password returns
`ErrPasswordRequired`. A PDF that has an owner password only needs no option. The password is not stored and is not put
in an error.

The engine accepts a password when it opens a document. This path was not run in the probe and needs a test first.

### 7. Line ends are LF

The engine separates lines with CR LF. The module replaces each CR LF with LF. It makes no other change to the text.

### 8. The API

```go
package pdftext

func New(opts ...Option) (*Extractor, error)
func (e *Extractor) Extract(ctx context.Context, r io.ReaderAt, size int64, opts ...ExtractOption) (*Document, error)
func (e *Extractor) Close() error

type Document struct{ Pages []Page }

type Page struct {
	Number        int        // starts at 1
	Text          string
	Status        PageStatus // PageText, PagePartial, PageNoText, PageUnreadable
	UnmappedChars int
}
```

Options set the largest document size, the largest page count and the memory limit of the engine. Each has a default.
The errors are `ErrNotPDF`, `ErrPasswordRequired`, `ErrLimitExceeded` and `ErrEngine`, matched with `errors.Is`.

`New` starts the engine. An `Extractor` is safe for concurrent use and runs one document at a time, because PDFium is
not safe for concurrent use.

### 9. A deadline closes the engine

The only way to stop the engine during a parse is to close the WebAssembly module. When the context of `Extract` ends
during a call, the `Extractor` closes the engine, returns the context error, and starts a new engine on the next call.
That next call takes about 1.2 s longer.

A document that fails, also one that exceeds the memory limit, does not need a new engine.

### 10. Tests build their PDF files

Each test builds its PDF in memory from a small writer in the test code. The repository gets no binary PDF and no font
file. The file for the memory limit is built against a small limit, so the race job stays fast. If the test for a
missing Unicode map needs an embedded font, the font has an open licence.

## Risks / Trade-offs

- [Memory of about 340 MB for each engine] → Document it. One `Extractor` serves all documents of a process.
- [The PDFium revision and its notices are unknown] → Ask the upstream project before the first tag. State the result in
  the module documentation.
- [The per-character flag is an experimental PDFium call, one call for each character] → Measure it on a page with many
  characters before the API is fixed. If it is slow, limit the characters of a page.
- [Reading order is heuristic] → Document it. Do not claim that the text has the order of the printed page.
- [A second version line] → The versioning document gets the rule, and the release steps name the tag.
- [AES-256 and real clinical PDFs are not checked] → State it in the pull request. Add a test when a generator is
  available.

## Migration Plan

Nothing to migrate. The method and the module are new.

## Open Questions

- Can Encapsulated Document `(0042,0011)` have an undefined length? The answer was not found in the standard. A test
  must show what the reader does with such a value.
