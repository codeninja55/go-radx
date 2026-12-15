# Proposal

## Why

A DICOM Encapsulated PDF instance holds a PDF document in Encapsulated Document `(0042,0011)`. A caller that wants the
text of that document has two problems today.

The first problem is the document bytes. The value has VR OB, so a writer pads an odd-length document with one NULL
byte. Encapsulated Document Length `(0042,0015)` gives the original length, but it is Type 3 (PS3.3 C.24.2). The library
has no accessor that applies this rule, so each caller writes it again. A caller that passes the padded value to a
strict PDF parser gets an error.

The second problem is the text. The library cannot read a PDF. A caller must select a PDF library, and the wrong
selection is expensive: on a 1.8 MB test file that inflates to 512 MiB, one pure Go library used about 19 GiB of memory,
and another used about 7 GiB.

## What Changes

- Add `DataSet.EncapsulatedDocument` to the `dicom` package. It returns the document bytes, the MIME type, and a state
  that tells the caller if the bytes are exact.
- Add a module `github.com/codeninja55/go-radx/pdftext` in the directory `pdftext/`. It extracts the text of a PDF, page
  by page, with limits on size, pages, memory and time. It imports nothing from the root module.
- The engine of `pdftext` is not decided. `design.md` compares eleven libraries and names two finalists: the pure Go
  library `github.com/giraffesyo/pdf`, and PDFium as WebAssembly through `github.com/klippa-app/go-pdfium`. Neither
  needs cgo. The API of `pdftext` hides the engine.
- Add a CI job that builds, tests, lints and scans the `pdftext` module with `GOWORK=off`.
- Document the two parts, and add a rule for the tag of a nested library module to `docs/development/versioning.md`.

The root module gets no new dependency. No existing behaviour changes.

Not in this change: optical character recognition (OCR) of scanned pages, extraction of images or tables as structures,
Encapsulated CDA and other MIME types, and a `radx` CLI command.

## Capabilities

### New Capabilities

- `dicom-encapsulated-document`: return the document of an Encapsulated Document instance and state if the bytes are
  exact.
- `pdf-text-extraction`: extract the text of a PDF with limits, and report the pages and characters that have no
  reliable text.

### Modified Capabilities

None.

## Impact

- Public API: one method and two types in `dicom`. One new module with its own version.
- Dependencies: none for the root module. The `pdftext` module requires one engine. `giraffesyo/pdf` has no dependency
  and needs Go 1.27.3. `go-pdfium` requires `wazero`, `golang.org/x/text` v0.44.0 and `golang.org/x/sys` v0.49.0.
- Cost for a caller of `pdftext`: with `giraffesyo/pdf`, about 10 MiB of memory and no start time. With `go-pdfium`,
  about 6 MB more binary size, about 1.2 s to start the engine, and about 340 MiB of resident memory for each engine.
  The figures are from macOS arm64 and, for `go-pdfium`, also from Linux arm64.
- Release: the `pdftext` module needs a tag of the form `pdftext/vX.Y.Z`. The release workflow starts on the tag pattern
  `v*`. By the pattern rules it does not start on that tag. This was not run.
- Protected health information (PHI): extracted text can hold PHI. The module does not log, and its errors hold no
  document text.

## Open questions

The maintainer decides these. Each has a recommendation in `design.md`.

1. The PDF engine: `giraffesyo/pdf` or `go-pdfium`.
2. The module path `pdftext` and the tag `pdftext/v0.1.0`.
3. Keep `pdftext` out of `go.work`.
4. The text of a page when the engine cannot decode some characters.
5. The result when Encapsulated Document Length disagrees with the value length.
6. Support for a user password.
7. Line ends in the extracted text.
