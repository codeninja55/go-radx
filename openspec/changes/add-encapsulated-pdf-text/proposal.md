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
- The engine of `pdftext` is the pure Go library `github.com/giraffesyo/pdf`. `design.md` compares eleven libraries
  and gives the reasons. The API of `pdftext` hides the engine, so a later change of engine does not change callers.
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
- Build: one change to the release workflow, so a `pdftext/` tag does not change the version of a `radx` build.
- Dependencies: none for the root module. The `pdftext` module requires `github.com/giraffesyo/pdf`, which has no
  dependency. The module needs Go 1.27.3, which is higher than the minimum of the root module.
- Cost for a caller of `pdftext`: about 10 MiB of memory with no document, and no start time. The figures are from
  macOS arm64.
- Release: the `pdftext` module needs a tag of the form `pdftext/vX.Y.Z`. The release workflow starts on the tag pattern
  `v*`. By the pattern rules it does not start on that tag. This was not run on GitHub. The workflow now names the
  `radx` tag for GoReleaser, because GoReleaser cannot read a `pdftext/` tag as a version.
- Protected health information (PHI): extracted text can hold PHI. The module does not log, and its errors hold no
  document text.

## Open questions

The maintainer decided question 1: the engine is `giraffesyo/pdf`. The maintainer merged the change with the
recommendation of `design.md` for questions 2 to 7, and decided question 8: the module reports such a PDF as damaged.

1. Decided. The PDF engine is `giraffesyo/pdf`.
2. The module path `pdftext` and the tag `pdftext/v0.1.0`.
3. Keep `pdftext` out of `go.work`.
4. The text of a page when the engine cannot decode some characters.
5. The result when Encapsulated Document Length disagrees with the value length.
6. Support for a user password.
7. Line ends in the extracted text.
8. The result for a PDF that is cut in a place where the engine still finds its pages.
