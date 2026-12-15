# Proposal

## Why

A gateway that stores a received instance under a study identity of its own must replace the Study Instance UID of the
DICOM file and leave every Series UID, every SOP Instance UID and every nested study reference as received. The nested
references then still name the original study, so the stored copy traces back to it without a mapping table. The only
UID operation in `v0.12.0` is a UID remapping, which replaces a UID value at every nesting level, so it also rewrites
each nested study reference that holds the same value.

`v0.12.0` already reads padded DS and IS values (#159), reads a VR UN element of undefined length as Implicit VR Little
Endian (#160), and sends compressed files with the STOW-RS client (#161). No test runs these together in the sequence
such a gateway runs: read a compressed file, replace the Study Instance UID, record the previous value, and store the
file.

## What Changes

- Add a Study Instance UID replacement to the `dicom` package: an operation that changes the top-level Study Instance
  UID `(0020,000D)` only, and returns the previous value in the form that the Original Attributes Sequence record
  accepts.
- Add one composed test that proves that sequence end to end against the in-repository STOW-RS server, with a compressed
  file.
- Add one test that states, as a fact, whether the library can extract the document bytes of an Encapsulated PDF object
  with its current API. No API is added for this.
- Release the result as `v0.13.0`.

Not changed:

- UID remapping (`ReplaceUIDs`) keeps its behaviour, except that it now ignores trailing NULL padding of a stored value.
- The DICOM JSON and XML encoders stay fail-closed for a DS or IS value that is not a number.

## Capabilities

### New Capabilities

- `dicom-uid-replacement`: replacement of UIDs in a data set and the record of the previous values. This change adds the
  requirements for the Study Instance UID replacement.

### Modified Capabilities

None. The repository has no main specs yet.

## Impact

- `dicom` package: one new exported method on `DataSet`. No existing signature changes.
- `dicomweb` tests: one new composed test. No production code changes in `dicomweb`.
- Documentation: `CHANGELOG.md`, the DICOM user guide entry for UID replacement, and `UBIQUITOUS_LANGUAGE.md` (three
  terms, already added).
- Not verified by this change: acceptance of a compressed transfer syntax by any third-party DICOMweb store. The
  composed test uses the in-repository server.
