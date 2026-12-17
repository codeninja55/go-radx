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

Not checked: AES-256 encryption, real clinical PDFs, and Linux on amd64. A user password with the correct password
was checked for `giraffesyo/pdf` with an RC4 file. Linux on arm64 gave the same memory figures for PDFium as macOS.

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

Decisions 1 to 7 match the open questions of the proposal. The maintainer decided decision 1. Each other one is a
recommendation until the maintainer confirms it.

### 1. The engine is `giraffesyo/pdf`

The maintainer decided this. The API in decision 8 hides the engine, so the decision can change later without a
change for callers.

`giraffesyo/pdf` is the better fit on the measurements: closest to the reference, 10 MiB with no document, limits and
cancellation in the library, source that can be read and pinned. `govulncheck` reports no vulnerability for the module
alone, and the package imports no network package and does not start a process. Its risks are its age (five months),
one author, few users, the Go 1.27.3 minimum, and glyphs that it drops with no count.

Two conditions come with the decision. First, the documentation states that a page with the status "no text" can
hold glyphs that the engine dropped (decision 4). Second, the corpus comparison of this section becomes a script in
the repository, so a version change of the engine is measured.

Alternative: `go-pdfium`. Rejected for the first version: 340 MiB for each engine, a binary build that cannot be
reproduced or scanned, a flag that is not reliable, and control characters in the text.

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

Alternative: a package in the root module. Rejected: every user of the root module would get the engine in the module
graph and the Go 1.27.3 minimum of the engine.

### 3. The module stays out of `go.work`

A workspace selects one version of each dependency and one Go version for all its modules. With `pdftext` in the
workspace, the root CI job that builds through the workspace would use the dependency versions of `pdftext`. The module
gets its own CI job with `GOWORK=off`. This differs from `cmd/radx`, which is in the workspace. The module states its
own `go` directive, and its CI job builds with that minimum version.

### 4. A problem that the engine reports is shown on the page

The engine drops a glyph that it cannot decode. It gives no count. For some causes it reports a warning for the page,
and for others it reports nothing. The module does not guess a character, and it shows what the engine reports:

- A page with text and no warning has the status "text".
- A page with text and a warning has the status "partial".
- A page with no text and a warning has the status "unreadable".
- A page with no text and no warning has the status "no text". The page can be a scan, a blank page, a page whose
  text is drawn as outlines, or a page whose glyphs the engine dropped with no report. The documentation states this.

The module removes control characters other than LF and TAB from the page text. It counts them, together with each
U+FFFD that the engine returned, in `UnmappedChars`. A count above zero gives the status "partial".

The status "text" means that the engine reported no problem. It does not prove that the text equals the printed page:
a PDF with a wrong Unicode map gives wrong text with no signal in every engine.

A warning that a limit of the engine was reached is not a page status. It is `ErrLimitExceeded` for the call
(decision 8), so a caller never gets part of a document as if it were all of it.

### 5. The accessor trims only a verified pad byte

`EncapsulatedDocument` returns a length state with three values. The Go names have the prefix `Encapsulated`, for
example `EncapsulatedLengthMatches`, because the short names are too general for the `dicom` package.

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
when no password is given and `ErrWrongPassword` when the given one does not open it. The engine has one error for
the two cases, so the module selects the error from the presence of the option. A PDF that has an owner password only
needs no option. The password is not stored and is not put in an error.

### 7. Line ends are LF

The engine separates lines with LF. The module replaces a CR LF or a lone CR with LF, so a caller sees one line end.
It makes no other change to the line structure.

### 8. The API

```go
package pdftext

func New(opts ...Option) (*Extractor, error)
func (e *Extractor) Extract(ctx context.Context, r io.ReaderAt, size int64, opts ...ExtractOption) (*Document, error)
func (e *Extractor) Close() error

type Document struct {
	Pages    []Page
	Engine   string // name and version of the engine, for an audit record
	Damaged  bool   // the engine reported a problem in the document structure, or the end marker is missing
}

type Page struct {
	Number        int        // starts at 1
	Text          string
	Status        PageStatus // PageText, PagePartial, PageNoText, PageUnreadable
	UnmappedChars int
}
```

`PageUnreadable` means that the document opened and this page gave a warning and no text. The other pages are still
returned. `Damaged` is true when the engine reports a warning for the document and not for one page, and when the
end marker is missing (decision 9a). The engine does not report every repair: it rebuilds a missing or wrong
cross-reference table with no report. Two reviews showed this, so the field does not claim more.

Limits, each with a default and an option:

| Limit | Proposed default |
|---|---|
| Document size | 64 MiB |
| Pages | 2,000 |
| Extracted text of one document | 16 MiB |
| Decoded size of one stream | 8 MiB |
| Time of one call, when the context has no earlier deadline | 60 s |

The errors are `ErrNotPDF`, `ErrPasswordRequired`, `ErrWrongPassword`, `ErrLimitExceeded`, `ErrEngine` and
`ErrClosed`, matched with `errors.Is`. `ErrEngine` is a failure of the engine that is not one of the others.

The engine has its own limits for the operators and glyphs of a page and for the size of the page list. When the
engine reports one of them, the call returns `ErrLimitExceeded`. Two limits of the engine do not cut text (the count
of images of a page, and the length of the warning list of a page), and the page is then "partial".

The module sets the limit of the engine for the decoded size of one stream to 8 MiB. The default of the engine is
64 MiB. A measurement showed why: the engine uses about 70 bytes of memory for each byte of a string in the page
content, before its glyph limit applies. A PDF of 121 KiB with one string of 60 MiB used 3.7 GiB. With 8 MiB the
largest use that was measured is about 530 MiB. This is a measured worst case and not a proven bound.

An error of the module does not wrap an error of the engine. A review showed that the cause in the chain held a name
from the document. The module passes on one error only: a read error of the reader of the caller.

The engine has no error value for a page list that is too large, and no code that tells its limits apart. The module
compares three message texts of the engine. A test for each one fails when a new engine version changes the text.

`Document.Engine` comes from the build information, so it names the version that the build of the caller selected.

An `Extractor` is safe for concurrent use. It extracts the pages of one document one after the other, so the memory of
a call does not grow with the number of processors. The text covers the page content and the text that annotations
paint on the page, such as a filled form field, as a viewer shows it. Text that a viewer does not show (invisible or
clipped) can be in the result. The documentation states both.

### 9. Cancellation

The context of `Extract` stops the call. The engine checks it between pages and during the work of a page. The
`Extractor` holds no state of a document, so a call after an error or a cancelled call needs no restart. `Close`
waits for no engine. It marks the `Extractor` as closed, and a later call returns `ErrClosed`.

### 9a. A cut PDF can read as pages with no text

When a PDF is cut, the engine searches the bytes for objects. If it finds the page tree and not the page content, it
returns the pages with no text and no warning. This was run: the first half of a two-page file gave two empty pages.
The module then reports "no text", which is wrong for a caller that reads it as "a scan".

The maintainer decided open question 8: the module reports such a document as damaged. `Damaged` is true when the
last 1,024 bytes of the document do not hold the end of a PDF as ISO 32000 defines it: a line that starts with the
`startxref` keyword, the offset of the cross-reference table, and the `%%EOF` marker, with white space between them.
The module does not make this an error, because readers accept such files. The module searches the last 1,024 bytes
and does not require the marker at the end, because bytes after the marker are common: a DICOM pad byte, a line end, a
DOS end-of-file byte, the data of a signing tool. The module does not check the bytes after the marker. The marker
text alone is not the end of a PDF: a comment or a line of page content can hold it. The keyword counts only at the
start of a line, so it is not part of a longer word or of a comment. The module reads 64 bytes before the window also,
so the keyword and the offset before a marker at the window start are known. The search is one read of the reader of
the caller. A reader has no context and a read can block, so the module checks the context and the time limit before
the read and again after it. When the reader holds fewer bytes than the size that the caller gave, the end of the
document is not read, and the module reports the document as damaged.

The rule has four limits. A document that was saved more than once holds more than one end, so a cut within 1,024
bytes after an earlier end is not reported. A complete document with more than 1,024 bytes after its marker is
reported as damaged. A document with a marker and no `startxref` line is reported as damaged. Such a document does not
conform, and the engine reads it only because it rebuilds the cross-reference table. A document with more than about
50 bytes of white space between the keyword and the marker can be reported as damaged, because the module reads 64
bytes before the window.

On the 1,132 files of the corpus the rule reports 8 more documents, 14 in total, and changes no other count. Of the 8,
5 hold no marker, 2 hold a marker and no `startxref` line, and 1 holds its marker 11,195 bytes before its end. Of the
1,126 corpus files that hold a marker in their last 1,024 bytes, 1,123 hold the full form. The other 3 have no
`startxref` line: the rule reports 2, and the engine cannot read the third as a PDF. A file from Ghostscript that was
cut at its half, and at three quarters, reads as two pages with no text, and the rule reports it. The rule is a sign
and not a defence: a producer that wants to hide a cut can add the three items.

### 10. Tests build their PDF files

Each test builds its PDF in memory from synthetic content. The repository gets no binary PDF and no font file. The
tests use the `pdftest` package of the engine as the writer, also for the encrypted files (RC4 and AES-128). The cost
is that the writer and the reader have one author, so a shared error would not show. Three checks do not depend on
that writer: files from Ghostscript and from Chrome were read through a DICOM file during the design, and the corpus
comparison reads 1,132 files of other producers.

The engine drops a character that it cannot decode, so a PDF cannot make it return a control character or U+FFFD. The
function that removes and counts such characters has its own test.

The test for a time limit uses the smallest limit, so it does not depend on timing. The test for a cut file uses a
generated file that is cut before its first object ends. The test for content that inflates builds a stream of about
100 KiB that inflates to 80 MiB.

## Risks / Trade-offs

- [The evidence is test files, not clinical documents] → State it in the pull request. Keep the corpus script, and
  run it on de-identified clinical PDFs when a caller can supply them.
- [One author for each finalist] → Pin the version. The API hides the engine, so a replacement does not change callers.
- [`giraffesyo/pdf` drops glyphs with no count] → Decision 4. Ask the upstream project for a count.
- [A cut PDF can read as pages with no text] → Decision 9a. The end marker is a sign and not a proof.
- [Reading order is heuristic] → Document it. Do not claim that the text has the order of the printed page.
- [A second version line and a higher minimum Go for one module] → The versioning document gets the rule.
- [AES-256 is not checked] → Add a test when a generator is available.

## Migration Plan

Nothing to migrate. The method and the module are new.

## Open Questions

None. The maintainer dropped task 2.13: a runnable example that joins `EncapsulatedDocument` and `Extract` needs a
module that requires the root module and `pdftext`, and the repository has no such module. The reference page has the
example, and it was compiled and run outside the repository.

## Results of checks

- GoReleaser with a `pdftext/` tag was run in a clone. With a `v*` tag and a `pdftext/` tag on one commit, it
  selected the `v*` tag. With a `pdftext/` tag as the nearest tag, the snapshot build failed: GoReleaser read
  `pdftext/v0.1.0` as the version. The release workflow now names the tag in `GORELEASER_CURRENT_TAG`, and the
  snapshot build passed with it.
- The changelog holds the entries of all modules. An entry of `pdftext` starts with the module name
  (`docs/development/versioning.md`).
