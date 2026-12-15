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

Eleven libraries were checked. Eight are out:

- `rsc.io/pdf`: not maintained, and it has an advisory.
- `unidoc/unipdf`: commercial licence. `gen2brain/go-fitz`: AGPL.
- `pdfcpu`: it has no text extraction. Its content extraction returns PDF operators.
- `ledongthuc/pdf` and `dslipak/pdf`: they join lines and table cells, reject a PDF that has one NULL pad byte, and
  return wrong characters with no flag when a font has no Unicode map. They have no limit that a caller can set.
  `ledongthuc/pdf` reached about 19 GiB resident through `Page.Content` on a 1.8 MB file that inflates to 512 MiB.
- `tsawler/tabula`: it failed on the simple generated file and used about 7 GiB on the same 1.8 MB file.
- `go-pdfkit/extract`: it returned 12 MB of text for one generated page with no limit, and it has no stated adoption.
  It was the one library that returned no characters for the font with no Unicode map.

Three were run on 11 generated files and on the 1,132 files of the pdf.js regression corpus (commit `79cabe3`). No file
holds real patient data. Poppler `pdftotext` is the reference. It is a second opinion, not the truth.

| Check | `giraffesyo/pdf` v0.10.0 | `onepdf` v1.0.1 | `go-pdfium` v1.21.6 (WebAssembly) |
|---|---|---|---|
| Kind | pure Go | pure Go | PDFium build 8193 in a 6 MB WebAssembly file |
| Licence | Apache-2.0 | MIT or Apache-2.0 | MIT wrapper, PDFium BSD-3-Clause and Apache-2.0 |
| Minimum Go | 1.27.3 | 1.24 | 1.26.0 |
| First commit, main author share | 2026-07, one author | 2026-12, one author | 2022, one author with 862 commits |
| Lines, pages and table cells kept apart | yes | cells on separate blocks | yes |
| PDF plus one NULL pad byte | read | read | read |
| Font with no Unicode map (generated) | correct text from the font program | correct text | wrong characters, flagged |
| First half of a PDF | 2 empty pages, no warning | 2 empty pages, no warning | error |
| 1.8 MB file that inflates to 512 MiB | limit warning, 0.1 s, 219 MiB | limit error, 0.2 s, 1,012 MiB | error, 0.5 s, 749 MiB with a 256 MiB engine limit |
| Cancellation | context | context | closes the engine |
| Corpus: panic or timeout | 0 | 0 | 0 |
| Corpus: errors | 19 | 16 | 18 |
| Corpus: time and peak memory | 1.3 s, 133 MiB | 2.8 s, 824 MiB | 13 s, 461 MiB |
| Corpus: mean word agreement with the reference (about 182 files) | 0.916 | 0.856 | 0.874 |
| Corpus: the one tool that disagrees with the three others (190 files) | 1 | 3 | 7 |
| Corpus: empty text where two others have text | 4 | 5 | 2 |
| Corpus: files with control characters in the text | 1 | not counted | 69 |
| Memory with no document | about 10 MiB | about 10 MiB | about 340 MiB, 1.2 s to start |

The two finalists fail in opposite ways.

`giraffesyo/pdf` drops a glyph that it cannot decode and gives no count. Four corpus files came back empty where
other tools had text. Two of them use Type 3 fonts, and for those the other tools returned readable text.

PDFium returns wrong characters for such a glyph and has a flag for each character. The flag is not reliable alone:
on one Type 3 file it marked 6,114 of 6,508 characters although the text was readable, and on another file it marked
none although the text was U+FFFD.

Facts about the PDFium build that the first version of this design did not have:

- The WebAssembly file is built from a patched fork of the PDFium build scripts that the main author of `go-pdfium`
  maintains. No attestation or checksum of the build was found. `govulncheck` does not see inside the file.
- By default `go-pdfium` mounts the host file system at `/` in the module and sends the engine output to the standard
  streams of the process. With an empty file system and both streams discarded, extraction works and a host path
  cannot be opened. This was run.
- An open upstream issue reports memory growth to a 1,536 MiB limit on a PDF of 447 pages with an older version.

Not checked: AES-256 encryption, real clinical PDFs, a user password with the correct password, and Linux on amd64.
Linux on arm64 gave the same memory figures for PDFium as macOS.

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

### 1. The engine is open: two finalists

The API in decision 8 hides the engine, so this decision can change later without a change for callers.

`giraffesyo/pdf` is the better fit on the measurements: closest to the reference, 10 MiB with no document, limits and
cancellation in the library, source that can be read and pinned. Its risks are its age (five months), one author,
few users, the Go 1.27.3 minimum, and glyphs that it drops with no count.

`go-pdfium` has the engine with the longest history. Its risks are the 340 MiB for each engine, a binary build that
cannot be reproduced or scanned, one author, a flag that is not reliable, and control characters in the text.

Recommendation: `giraffesyo/pdf`, with two conditions. First, the module finds a way to report dropped glyphs, or the
documentation states that a page with the status "no text" can hold glyphs that the engine dropped. Second, the
corpus comparison of this section becomes a script in the repository, so a version change of the engine is measured.
Confidence: moderate to low, because the evidence is test files and not clinical documents.

Alternative: `go-pdfium`. Select it if engine history weighs more than footprint and build provenance. It then needs
the sandbox settings above as fixed settings of the module.

Alternative: both engines behind one option. Rejected for the first version: two engines double the test surface.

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

A workspace selects one version of each dependency and one Go version for all its modules. With `pdftext` in the
workspace, the root CI job that builds through the workspace would use the dependency versions of `pdftext`. The module
gets its own CI job with `GOWORK=off`. This differs from `cmd/radx`, which is in the workspace. The module states its
own `go` directive, and its CI job builds with that minimum version.

### 4. A character that the engine cannot decode is not guessed

The page text never holds a character that the engine marks as not decodable. Where the engine reports such
characters, the page text holds U+FFFD in their place, the page reports the count, and the status is "partial". Where
the engine drops them with no report, the documentation states it. Control characters other than LF and TAB are
removed from the text and counted in the same way.

The status "text" means that the engine reported no problem. It does not prove that the text equals the printed page:
a PDF with a wrong Unicode map gives wrong text with no signal in every engine.

### 5. The accessor trims only a verified pad byte

`EncapsulatedDocument` returns a length state with three values:

- `LengthMatches`: the bytes are exact. Either the length element equals the stored length. Or the stored length is
  even, the length element equals the stored length less one, and the last stored byte is NULL. The bytes are then
  trimmed by that one byte.
- `LengthAbsent`: the length element is absent or has no value. The bytes are the value as stored. The last byte can
  be a pad byte.
- `LengthDisagrees`: every other case, also a length element with more than one value, a length element that cannot
  be loaded, and a length less one where the last byte is not NULL. The bytes are the value as stored.

The method returns a `*ValueError` when Encapsulated Document is absent, when its value cannot be loaded, and when its
value is not a byte value. The last case covers an undefined length: the reader parses every value of undefined length
other than Pixel Data as a sequence, so such an element arrives with VR SQ.

The method reads the length element through the element value and not through `GetInt`, because `GetInt` returns the
first of several values and hides a load error.

The returned bytes are a copy. A caller can change them and the data set stays as it was. The cost is one more
allocation of the document size, which the documentation states. The method does not check the MIME type.

### 6. A user password is an option of one call

`Extract` accepts an option that gives the password. A PDF that needs a user password returns `ErrPasswordRequired`
when no password is given and `ErrWrongPassword` when the given one does not open it. A PDF that has an owner password
only needs no option. The password is not stored and is not put in an error.

### 7. Line ends are LF

The engine separates lines with CR LF. The module replaces each CR LF with LF. It makes no other change to the text.

### 8. The API

```go
package pdftext

func New(opts ...Option) (*Extractor, error)
func (e *Extractor) Extract(ctx context.Context, r io.ReaderAt, size int64, opts ...ExtractOption) (*Document, error)
func (e *Extractor) Close() error

type Document struct {
	Pages  []Page
	Engine string // name and version of the engine, for an audit record
}

type Page struct {
	Number        int        // starts at 1
	Text          string
	Status        PageStatus // PageText, PagePartial, PageNoText, PageUnreadable
	UnmappedChars int
}
```

`PageUnreadable` means that the document opened and this page failed. The other pages are still returned.

Limits, each with a default and an option:

| Limit | Proposed default |
|---|---|
| Document size | 64 MiB |
| Pages | 2,000 |
| Extracted text of one document | 16 MiB |
| Time of one call, when the context has no earlier deadline | 60 s |
| Engine memory (`go-pdfium` only) | 512 MiB |

The errors are `ErrNotPDF`, `ErrPasswordRequired`, `ErrWrongPassword`, `ErrLimitExceeded`, `ErrEngine` and
`ErrClosed`, matched with `errors.Is`. `ErrEngine` is a failure of the engine that is not one of the others.

An `Extractor` is safe for concurrent use. The text covers the page content. Text of annotations and form fields is
not extracted in the first version, and text that a viewer does not show (invisible or clipped) can be in the result.
The documentation states both.

### 9. Cancellation and restart

With `giraffesyo/pdf`, the context of `Extract` stops the call and nothing else is needed.

With `go-pdfium`, the only way to stop the engine during a parse is to close the WebAssembly module. The rules are then:

- A call that waits for the engine returns when its context ends.
- When a context ends during a parse, the `Extractor` closes the engine and returns the context error.
- The next call starts a new engine. The start does not use the context of that call, so a short deadline cannot
  prevent it. If the start fails, the call returns `ErrEngine` and the call after it tries again.
- After each engine error, also a memory limit, the `Extractor` starts a new engine. Documents of two patients then
  never share an engine that failed.
- `Close` waits for a running call.

### 10. Tests build their PDF files

Each test builds its PDF in memory from a small writer in the test code. The repository gets no binary PDF and no font
file. An encrypted file needs an RC4 writer of about 60 lines in the test code. The test for a deadline uses a
generated page with a known large operator count and a deadline of zero, so it does not depend on timing. The test for
a truncated file uses a generated file whose first half is known to be unreadable.

## Risks / Trade-offs

- [The evidence is test files, not clinical documents] → State it in the pull request. Keep the corpus script, and
  run it on de-identified clinical PDFs when a caller can supply them.
- [One author for each finalist] → Pin the version. The API hides the engine, so a replacement does not change callers.
- [`giraffesyo/pdf` drops glyphs with no count] → Decision 4. Ask the upstream project for a count.
- [`go-pdfium`: 340 MiB for each engine, and a binary build with no provenance] → Decision 1 names both as reasons
  against it.
- [Reading order is heuristic] → Document it. Do not claim that the text has the order of the printed page.
- [A second version line and a higher minimum Go for one module] → The versioning document gets the rule.
- [AES-256 is not checked] → Add a test when a generator is available.

## Migration Plan

Nothing to migrate. The method and the module are new.

## Open Questions

- How does GoReleaser treat a tag `pdftext/vX.Y.Z` on the commit of a root tag? The `radx` configuration has no rule
  for it. A snapshot build must show it before the first tag.
- How does the changelog separate the entries of `pdftext` from the entries of the root module?
