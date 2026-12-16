# PDF text extraction

!!! note "Status: implemented, pre-1.0 experimental"

    The `pdftext` module is a separate Go module with its own version. Like every go-radx package it is pre-1.0 and
    experimental, so the API can change between `v0.x` releases.

The `pdftext` module extracts the text of a PDF document, page by page. It is made for untrusted input, such as the
document of a DICOM Encapsulated PDF instance, so each call has limits on size, pages, text and time.

`pdftext` is not part of the root module. You add it only when you need it, and a user of `dicom` gets no PDF
dependency:

```bash
go get github.com/codeninja55/go-radx/pdftext
```

The module needs Go 1.27.3 or later, which is higher than the minimum of the root module. It imports nothing from
the root module, builds with cgo off, and imports no network package.

## Extract the text of a PDF

```go
extractor, err := pdftext.New()
if err != nil {
    return err
}
defer extractor.Close()

doc, err := extractor.Extract(ctx, bytes.NewReader(document), int64(len(document)))
if err != nil {
    return err
}
for _, page := range doc.Pages {
    fmt.Println(page.Number, page.Status, page.Text)
}
```

An `Extractor` holds no state of a document and is safe for concurrent use. Create one and use it for all calls.

## Extract the text of an Encapsulated PDF instance

`DataSet.EncapsulatedDocument` in the `dicom` package returns the document bytes. See
[the DICOM reference](dicom.md#encapsulated-document).

```go
encapsulated, err := file.DataSet.EncapsulatedDocument()
if err != nil {
    return err
}
doc, err := extractor.Extract(ctx, bytes.NewReader(encapsulated.Bytes), int64(len(encapsulated.Bytes)))
```

A document that still has its DICOM pad byte is read: one NULL byte after the PDF does not change the result.

## The result

```go
type Document struct {
    Pages    []Page
    Engine   string // name and version of the engine, for an audit record
    Damaged  bool   // the engine reported a problem in the document structure, or the end marker is missing
}

type Page struct {
    Number        int        // starts at 1
    Text          string     // lines are separated by LF
    Status        PageStatus
    UnmappedChars int
}
```

Each page has one status:

| Status | Meaning |
|---|---|
| `PageText` | The page has text and the engine reported no problem. |
| `PagePartial` | The page has text, and the engine reported a problem or the text held characters with no reliable value. |
| `PageNoText` | The engine returned no text and no problem. |
| `PageUnreadable` | The engine reported a problem and returned no text. |

`UnmappedChars` counts each control character other than LF and TAB that the module removed from the text, and each
U+FFFD in the text.

`Damaged` is true in two cases:

- The engine reports a problem in the structure of the document and reads the document in spite of it.
- The last 1,024 bytes of the document do not hold the end of a PDF: a line that starts with the `startxref` keyword,
  then a number and the `%%EOF` marker, with white space between them. This is the sign of a document that is cut.
  Bytes after the marker, such as the pad byte of a DICOM value, do not set the field. The rule is a sign and not a
  proof: a document that was saved more than once holds more than one end. The field is also true when your reader
  holds fewer bytes than the size that you give.

The engine does not report every repair: it rebuilds a missing or wrong cross-reference table with no report. A
false value does not prove that the document is intact.

## What a status does not tell you

- `PageText` does not prove that the text equals the printed page. A PDF whose font has a wrong Unicode map gives
  wrong text with no signal.
- `PageNoText` has more than one cause. The page can be a scan, a blank page, or a page whose text is drawn as
  outlines. It can also be a page whose characters the engine cannot decode: the engine drops such a character and,
  for some causes, reports nothing.
- A PDF that is cut can read as pages with `PageNoText` when the engine still finds its page list and not its page
  content. `Document.Damaged` is then true, because the end marker is missing. Do not read `PageNoText` of a damaged
  document as "a scan".

The module does not run optical character recognition (OCR).

## Limits

Each limit has a default and an option of `New`. A document that exceeds a limit returns an error that matches
`ErrLimitExceeded`, and the call returns no part of the document.

| Limit | Default | Option |
|---|---|---|
| Document size | 64 MiB | `WithMaxDocumentSize` |
| Pages | 2,000 | `WithMaxPages` |
| Extracted text of one document | 16 MiB | `WithMaxTextSize` |
| Decoded size of one stream | 8 MiB | `WithMaxStreamSize` |
| Time of one call | 60 s | `WithTimeout` |

The engine has its own limits for the operators and glyphs of one page and for the size of the page list. When the
engine reaches one of them, the call returns `ErrLimitExceeded`. Two limits of the engine do not cut text, and the
page then has the status `PagePartial`: more than 10,000 images on one page, and more than 255 problems on one page.
After 255 problems the engine stops its list of problems for that page. A limit that the page reaches after that
point is then not reported, so treat the text of such a page as incomplete.

The stream limit bounds the memory of a call. The engine can use about 70 bytes of memory for each decoded byte of
page content. With the default, the largest use that was measured is about 530 MiB, for a PDF of 14 KiB whose page
is one string of 7 MiB. With the default of the engine (64 MiB), a PDF of 121 KiB used 3.7 GiB. Raise
`WithMaxStreamSize` only for documents that you trust. A stream above the limit can also be a large embedded font:
the call then returns `ErrLimitExceeded`.

The context of `Extract` stops the call. When the context has a deadline that is earlier than the time limit, the
call returns the error of the context.

## Errors

Match the errors with `errors.Is`.

| Error | Meaning |
|---|---|
| `ErrNotPDF` | The engine cannot read the input as a PDF. |
| `ErrPasswordRequired` | The document needs a user password and the call gave none. |
| `ErrWrongPassword` | The password from `WithPassword` does not open the document. |
| `ErrLimitExceeded` | The document exceeds a limit of the `Extractor` or of the engine. |
| `ErrEngine` | A failure of the engine that is not one of the others. |
| `ErrClosed` | The `Extractor` is closed. |

A PDF that has an owner password and no user password needs no option. For a PDF with a user password, give the
password for one call:

```go
doc, err := extractor.Extract(ctx, r, size, pdftext.WithPassword(password))
```

## Protected health information

Extracted text can hold protected health information (PHI). The module does not log. An error of the module holds
no text and no bytes of the document, in its text and in its chain: the module does not wrap an error of the engine.
The one error that the module passes on is a read error of your own reader.

## Text order and content

- The text is in the reading order that the engine works out from the positions of the characters. This order is
  heuristic. Do not rely on it for a page with columns or tables.
- The text includes the text that annotations paint on the page, such as a filled form field.
- The text can include text that a viewer does not show, such as invisible or clipped text.

## Engine

The engine is [`github.com/giraffesyo/pdf`](https://github.com/giraffesyo/pdf) v0.10.0, a pure Go library under the
Apache-2.0 licence. `Document.Engine` holds the name and the version that your build selected, which can be later
than the version that the module requires. The module hides the engine, so a later change of engine does not change
your code.

Before a version change of the engine, a maintainer runs the corpus comparison on a directory of PDF files with the
old and the new version:

```bash
cd pdftext
GOWORK=off go run ./cmd/corpus-compare <directory>
```

The command prints counts only. It compares the text with Poppler `pdftotext` when that program is installed. The
baseline for v0.10.0 on the 1,132 files of the pdf.js test set (commit `79cabe3`) is: 19 files failed, 14 documents
with reported damage, 1,481 pages with text, 32 partial, 448 with no text, 35 unreadable, and a mean word agreement
of 0.888 on 147 files.

## Not verified

- AES-256 encryption.
- Real clinical PDF documents. The tests use synthetic files, and the corpus is the public pdf.js test set.

## See also

- [DICOM reference](dicom.md#encapsulated-document)
- [Versioning and API stability](../development/versioning.md#nested-library-modules)
