# Design

## Context

See `proposal.md` for the motivation. The state of the code at `v0.12.0`:

- `dicom/uid_replace.go` holds `DataSet.ReplaceUIDs(map[UID]UID) (*DataSet, error)` and `File.ReplaceUIDs`. The map is
  keyed by UID value, and the walk covers every nesting level. The returned data set has the form of the single item of
  the Modified Attributes Sequence `(0400,0550)`.
- `dicom/original_attributes.go` holds `DataSet.AppendOriginalAttributes(OriginalAttributes)`. It rejects a record whose
  `Previous` is nil or empty.
- `dicomweb/client.go` holds `StoreFiles` and `StoreFilesToStudy`, which encode each file in the transfer syntax of its
  File Meta and leave a compressed fragment stream unchanged. `dicomweb/store_files_test.go` proves this for a file that
  was read and not modified.
- Tests for the shipped fixes exist: `dicom/numeric_string_test.go` (DS and IS read, #159) and
  `dicom/un_sequence_test.go` (VR UN of undefined length, #160).
- `testdata/dicom/` holds compressed fixtures (for example `liver_j2k.dcm`, `liver_rle.dcm`). It holds no Encapsulated
  PDF fixture.

Constraints: the repository rule "tolerance is not guessing" (never invent a value), the rule that no error or log holds
PHI, and the minimum Go version 1.26.4.

## Goals / Non-Goals

**Goals:**

- One operation that a caller can use with one argument and cannot misuse to change a nested study reference.
- The same composition as UID remapping: the returned record goes straight to `AppendOriginalAttributes`.
- A test that fails if a later change makes a metadata edit alter compressed pixel data.

**Non-Goals:**

- A general replacement keyed by tag.
- A function that derives a replacement UID. The caller supplies it.
- A helper API for Encapsulated PDF extraction.
- A test against a third-party DICOMweb store.
- New tests for #159 and #160. The existing tests cover them and pass on this branch.

## Decisions

### 1. A method specific to the Study Instance UID

Signature: `func (ds *DataSet) ReplaceStudyInstanceUID(uid UID) (*DataSet, error)` in `dicom/uid_replace.go`.

Alternative considered: `ReplaceTopLevelUIDs(map[Tag]UID)`. Rejected. Nothing needs it, and a top-level SOP Instance UID
change through it would leave the File Meta `(0002,0003)` stale. The Study Instance UID has no copy in the File Meta, so
no `File` variant is needed.

Alternative considered: an option on `ReplaceUIDs` that limits the walk to the top level. Rejected. A value-keyed map
with a depth limit would still change a top-level element other than `(0020,000D)` that holds the same value, which is
not the agreed behaviour.

No ADR: the method is additive and easy to reverse before `v1.0`.

### 2. The return value mirrors `ReplaceUIDs`

The method returns a new `*DataSet` that holds the `(0020,000D)` element with its previous value. When the replacement
equals the current value, it returns an empty data set and a nil error. The caller must not append an Original
Attributes item in that case, and `AppendOriginalAttributes` already rejects an empty record, so a caller that forgets
the check gets an error and not a false audit entry.

The comparison trims trailing NUL and SPACE from the stored value. The reader removes one pad byte, and a non-conformant
value can hold more. The record holds the stored element as received, padding included.

A current value that is readable text but not a conformant UID is replaced, and the record keeps that text. The rule
"keep what was received" applies to the record, and only the replacement must be conformant. The method fails for the
current value only when it is absent, empty (padding only counts as empty), multi-valued, or cannot be loaded.

### 3. Failures use `*ValueError`

For an absent, empty, multi-valued or unreadable Study Instance UID, the method returns
`*ValueError{Tag: TagStudyInstanceUID, VR: VRUI, Msg: ...}`. For an invalid replacement, it wraps the error of
`UID.Validate`, with the same message prefix that `checkUIDReplacements` uses. No new error type. The messages hold no
UID value. The method validates everything before it calls `ds.Set`, so the data set is unchanged on every error path.

Alternative considered: a sentinel `ErrNoStudyInstanceUID`. Rejected for now. `errors.As` on `*ValueError` with the tag
gives the caller the same information, and the package has no sentinel of this kind today.

### 4. The composed test lives in `dicomweb`

The test is in the `dicomweb` package tests, because that package holds both the client and the STOW-RS server handler,
and it already imports `dicom`. It uses a real compressed fixture from `testdata/dicom/`, an `httptest` server that runs
the in-repository STOW-RS handler, and `StoreFiles`. The backend is the `postedBackend` test double of
`dicomweb/posted_instance_test.go`, which implements `InstanceStoreBackend` and keeps each `PostedInstance` with its
bytes, so the test reads back exactly what the server accepted.

The replacement UID is a literal in the UUID-derived `2.25` form (PS3.5 B.2).

To prove "nested study reference unchanged" in the same test, the test adds a Request Attributes Sequence item and a
Referenced Study Sequence item that hold the original Study Instance UID, when the fixture does not hold one. A fixture
keeps the nested reference it has. A codec fixture that holds no Study or Series Instance UID gets a synthetic one
before the sequence runs.

### 5. Encapsulated PDF: a test, not an API

The test builds an Encapsulated PDF data set in memory (SOP Class `1.2.840.10008.5.1.4.1.1.104.1`, Encapsulated Document
`(0042,0011)` with an odd-length document, Encapsulated Document Length `(0042,0015)`), writes it as Part 10, reads it,
and extracts the document bytes with the existing accessors. The document has an odd length on purpose: an OB value is
padded to an even length, so the test shows whether the caller must trim to `(0042,0015)`. The test states the result.

## Risks / Trade-offs

- [A caller uses `ReplaceUIDs` by habit where only the top level must change, and changes nested study references] → The
  doc comment of each method names the other, and the glossary separates "UID remapping" from "Study Instance UID
  replacement".
- [The in-repository STOW-RS server accepts what a third-party store rejects] → Stated as not verified in the proposal
  and the pull request. A consumer proves acceptance against the store it uses.
- [The whole-file rewrite holds the file in memory several times over] → Known. Out of scope here, and unchanged by this
  method.
- [The Encapsulated PDF test shows a gap] → Then the test records the gap as a skipped or failing expectation with a
  clear message. This change still adds no API.

## Migration Plan

Additive. Release as `v0.13.0` after merge. Rollback is a revert of one commit set.
