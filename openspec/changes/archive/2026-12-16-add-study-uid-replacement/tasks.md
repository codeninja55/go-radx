# Tasks

## 1. Study Instance UID replacement

- [x] 1.1 Add failing tests in `dicom/study_uid_replace_test.go` for the replaced top-level value, the kept nested study
  reference, the kept Series and SOP Instance UIDs, and the kept Original Attributes Sequence. Verify:
  `go test ./dicom -run StudyInstanceUID` fails because the method does not exist.
- [x] 1.2 Add `DataSet.ReplaceStudyInstanceUID` to `dicom/uid_replace.go` with a doc comment that names `ReplaceUIDs` as
  the operation for every nesting level. Verify: the tests of 1.1 pass.
- [x] 1.3 Add tests for the returned record: it holds exactly the previous Study Instance UID, and
  `AppendOriginalAttributes` accepts it. Verify: `go test ./dicom -run StudyInstanceUID` passes.
- [x] 1.4 Add tests, then the behaviour, for a replacement equal to the current value, with and without a trailing SPACE
  in the stored value. Verify: the data set is unchanged, the record is empty, the error is nil.
- [x] 1.5 Add tests, then the behaviour, for each failure: absent, empty, multi-valued Study Instance UID, a value that
  cannot be loaded, and an invalid replacement. Add the passing case of a current value that is readable but not a
  conformant UID. Verify: each returns an error that `errors.As` matches as documented, and the data set equals its
  state before the call.
- [x] 1.6 Add a test that the error text of each failure contains neither the current UID nor the replacement. Verify:
  the test passes.
- [x] 1.7 Add a line to the doc comment of `ReplaceUIDs` that names `ReplaceStudyInstanceUID` for the top-level case.
  Verify: `go doc ./dicom DataSet.ReplaceUIDs` shows it.
- [x] 1.8 Document the method in `docs/reference/dicom.md` next to `ReplaceUIDs`, with a runnable example that replaces
  the UID and appends the Original Attributes item. Verify: the example compiles as a Go example test and
  `mise docs:build` succeeds.

## 2. Composed store test

- [x] 2.1 Add a test in the `dicomweb` package that reads a compressed fixture from `testdata/dicom/`, adds a Referenced
  Study Sequence item with the original Study Instance UID, replaces the Study Instance UID with a UID in the `2.25`
  form, appends the Original Attributes item, and sends the file with `StoreFiles` to the in-repository STOW-RS handler.
  Verify: the test passes and asserts every THEN line of the scenario "Replace, record and store against the
  in-repository store".
- [x] 2.2 Run the test of 2.1 for one fixture per compressed family that `testdata/dicom/` holds (JPEG 2000, JPEG-LS,
  RLE at minimum). Verify: one subtest per fixture passes, and each asserts byte-identical fragments.

## 3. Encapsulated PDF fact

- [x] 3.1 Add a test in the `dicom` package that builds an Encapsulated PDF data set with an odd-length document, writes
  and reads it as Part 10, and extracts the document bytes with the existing API. Verify: the test passes and its name
  and comment state whether the caller must trim to Encapsulated Document Length `(0042,0015)`.

## 4. Integration and release preparation

- [x] 4.1 Run the tests that prove the shipped fixes and record the result for the pull request:
  `go test ./dicom -run 'NumericString|PaddedNumeric|UNUndefinedLength'` and `go test ./dicomweb -run StoreFiles`.
  Verify: all pass on the branch.
- [x] 4.2 Run the full check that CI runs (tests with the race detector, lint, conformance-drift). Verify: all pass, or
  each failure is reported with its output.
- [x] 4.3 Add the `[Unreleased]` entry to `CHANGELOG.md` for `ReplaceStudyInstanceUID`, with the pull request number
  after the pull request exists. Verify: the entry follows the Keep a Changelog form of the `0.12.0` entries.
- [x] 4.4 State in the pull request body that acceptance by a third-party DICOMweb store is not verified. Verify: the
  statement is in the body.

## Workflow follow-up

- Release `v0.13.0` after the pull request merges.
- Archive the change after the release.
