# Tasks

## 1. Encapsulated document accessor

- [x] 1.1 Test: length element equals the value length, and equals it less one with a NULL last byte. Then add
  `DataSet.EncapsulatedDocument` with the "matches" state in `dicom`.
- [x] 1.2 Test: length element absent, length element with no value, and MIME type absent. Then add the "absent" state.
- [x] 1.3 Test: length element larger, much smaller, two values, less one with a last byte that is not NULL, and an odd
  stored length. Then add the "disagrees" state.
- [x] 1.4 Test: document absent, deferred value whose load fails, and a value of undefined length. Then return
  `*ValueError` with no document bytes in its text.
- [x] 1.5 Test: a data set written after the call, and after a change of the returned bytes, equals one written before.
- [x] 1.6 Correct the comment in `dicom/encapsulated_document_test.go` that says the document needs no helper.
- [x] 1.7 Add a runnable example for `EncapsulatedDocument`.

## 2. The `pdftext` module

- [x] 2.1 Create the module `pdftext/` with its `go.mod`, and add a PDF writer for tests that builds files in memory.
- [x] 2.2 Test: two pages with text, two lines on one page, compressed content. Then add `New`, `Extract` and `Close`
  with the page result.
- [x] 2.3 Test: one NULL byte after the document, and the engine name in the result.
- [x] 2.4 Test: page with only a drawing. Then add the "no text" status.
- [x] 2.5 Test: control character, U+FFFD from the engine, and a page with text and a warning. Then add the count and
  the "partial" status.
- [x] 2.6 Test: a PDF whose second page gives a warning and no text. Then add the "unreadable" status.
- [x] 2.7 Test: empty input, input that is not a PDF, PDF cut before its first object ends. Then add `ErrNotPDF`.
- [x] 2.8 Test: owner password only, user password with none, correct and wrong password. Then add
  `ErrPasswordRequired`, `ErrWrongPassword` and the password option.
- [x] 2.9 Test: size limit, page limit, text limit, time limit, content that inflates, and a good PDF after a limit
  error. Then add the limits and `ErrLimitExceeded`.
- [x] 2.10 Test: context done before the call, and a good PDF after a context error.
- [x] 2.11 Test: an error for a damaged document holds no document text.
- [x] 2.12 Test: calls from two goroutines, and a call after close. Then add `ErrClosed` and `ErrEngine`.
- [x] 2.13 Dropped: Add a runnable example that joins `EncapsulatedDocument` and `Extract`, in a place that does not
  make the module import the root module. The example needs a third module, and the reference page has the example.
- [x] 2.14 Test: a PDF whose last 1,024 bytes do not hold `startxref`, a number and the end marker is damaged, and
  bytes after the marker are accepted. Then add the check.

## 3. Build and release

- [x] 3.1 Add a CI job for `pdftext` with `GOWORK=off`: build with cgo off, vet, format check, race tests, lint,
  `govulncheck`.
- [x] 3.2 Check that the module graph of `pdftext` does not hold the root module.
- [x] 3.3 Add the rule for the tag of a nested library module to `docs/development/versioning.md`.
- [x] 3.4 State the engine, its version and its licence notices in the module documentation.
- [x] 3.5 Add the corpus comparison as a script that a maintainer runs before a version change of the engine.
- [x] 3.6 Run a GoReleaser snapshot with a `pdftext/` tag on the commit and record the result.
- [x] 3.7 Check that the package list of the `pdftext` library package holds no `net` package and no `os/exec`.

## 4. Documentation

- [x] 4.1 Document `EncapsulatedDocument` in `docs/reference/dicom.md` and in the DICOM conformance statement.
- [x] 4.2 Add a reference page for `pdftext` with the limits, the costs, and what the module does not do. Add it to
  `mkdocs.yml`.
- [x] 4.3 Add the terms to `UBIQUITOUS_LANGUAGE.md`.
- [x] 4.4 Add the changelog entries with the pull request number.
- [x] 4.5 State in the pull request body what is not verified.
