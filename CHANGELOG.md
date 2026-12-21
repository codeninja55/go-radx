# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

This changelog begins with the re-foundation of `go-radx`. Earlier `v0.x` tags belong to the
legacy codebase (`legacy-main`) and are not continued here.

## [Unreleased]

### Added

- Map HL7 and FHIR orders to DICOM Modality Worklist items. ([#201](https://github.com/codeninja55/go-radx/pull/201))
- FHIR R4 and R5 callers can opt into lenient decoding to retain unknown codes and opaque contained resources. `Validate` reports their field paths, and `RawResource.RawJSON()` returns the original contained object bytes. ([#200](https://github.com/codeninja55/go-radx/pull/200))
- The R4 and R5 converters return one DiagnosticReport per ORU result group or one ServiceRequest per ORM order and request pair. Callers can inspect each group's conversion report and error in message order. ([#198](https://github.com/codeninja55/go-radx/pull/198))
- `dimse.StorageSyntaxForFile` pairs the data set's SOP Class with the File Meta transfer syntax for negotiation. `Association.StoreFile` sends the Part 10 file through `Store` using that declared syntax. ([#196](https://github.com/codeninja55/go-radx/pull/196))
- `radx scp` accepts compressed instances by default. Repeat `--transfer-syntax` to select encodings or use
  `--transfer-syntax none` to disable compressed reception. ([#195](https://github.com/codeninja55/go-radx/pull/195))
- `radx get` accepts repeated `--transfer-syntax` flags to request compressed instances over C-GET.
  ([#194](https://github.com/codeninja55/go-radx/pull/194))
- DIMSE interop tests verify JPEG 2000 and JPEG-LS lossless C-STORE and C-GET round trips with Orthanc and dcm4chee, including byte-for-byte pixel fragment checks. ([#193](https://github.com/codeninja55/go-radx/pull/193))
- `convert.DiagnosticReportToMDMR4` and `convert.DiagnosticReportToMDMR5` build HL7 v2 MDM^T02 messages from inline report attachments. ([#192](https://github.com/codeninja55/go-radx/pull/192))
- `convert.DiagnosticReportToORUR4` and `convert.DiagnosticReportToORUR5` build HL7 v2 ORU^R01 messages from FHIR reports and related resources. ([#190](https://github.com/codeninja55/go-radx/pull/190))
- `radx --version` lists registered pixel codecs and shows decode and encode support by transfer syntax. ([#189])
- The [radx codec packaging decision record](docs/development/radx-codec-packaging.md) describes full-only releases with bundled codecs and how the release workflow builds and verifies them. ([#189])
- `dimse.WithStoreTransferSyntax` supplies the declared transfer syntax to `Association.Store`. For the data set's
  SOP Class, an encapsulated declaration with Pixel Data selects the first exact accepted match. An absent or
  non-encapsulated declaration, or a data set without Pixel Data, selects the first accepted non-encapsulated
  context (PS3.5 A.4). DIMSE sends encapsulated pixel data unchanged in an exact accepted match. (#188)
- `dimse.AddDedicatedContexts` adds one dedicated presentation context per distinct encapsulated SOP Class and
  transfer syntax pair supplied as a `dimse.StorageSyntax`. For a SOP Class that the base list does not cover, it
  also adds one context with `dimse.DefaultTransferSyntaxes`, so that the proposal offers Implicit VR Little Endian
  for each SOP Class (PS3.5 10.1). It returns a `*dimse.ValidationError` for an empty or
  unrecognised transfer syntax or if the result would exceed 128 presentation contexts. (#188)
- `dimse.AssociationNoAcceptedContext` identifies a missing presentation context on an established association.
  The `*dimse.AssociationError` carries `SOPClassUID` when valid and `TransferSyntax` when encapsulated pixel data
  requires an exact match. (#188)
- `dimse.GetFileHandler` and `dimse.MoveFileHandler` yield Part 10 files so the server can use the transfer syntax
  from File Meta Information. The Move SCP reopens its destination association with the Storage preset and all
  known pairs when encapsulated pixel data requires a new SOP Class and transfer syntax pair. (#188)
- The final C-GET and C-MOVE responses of the server carry the Failed SOP Instance UID List (0008,0058) for a
  Failure, Warning or Cancel status when at least one sub-operation failed (PS3.4 C.4.2.1.4.2 and C.4.3.1.3.2). (#188)
- `dimse.RetrieveCounter` is an optional interface of a C-GET or C-MOVE handler. When a handler supplies the number
  of matches, each Pending response carries Number of Remaining Sub-operations (PS3.4 C.4.2.1.6 and C.4.3.1.5). (#188)
- `dicom.DecompressPixelData` decodes encapsulated pixel data once into native pixel data. It fails with
  `dicom.ErrDecodedFrameMismatch` unless the frames match the Image Pixel attributes, checks a context before each
  frame, and returns a `*dicom.LimitExceededError` before it decodes pixel data over a byte limit. (#188)
- `dimse.WithMaxDecompressedPixelData` sets the largest native pixel data of one instance that a send decompresses
  (default 256 MiB). (#188)
- `dicom.TransferSyntax.IsRecognised` reports whether the data set reader and writer support a transfer syntax,
  independently of pixel codec availability. (#188)
- `radx store` scans file headers up to Pixel Data before opening associations when you omit `--transcode-to`.
  It proposes a dedicated presentation context per distinct recognised encapsulated SOP Class and transfer syntax
  pair and sends encapsulated pixel data unchanged when the peer accepts the declared transfer syntax. (#188)
- Added regression tests for HL7 v2 custom delimiters, FHIR R4 resource decoding, PDF page extraction, DICOM association negotiation and data transfer followed by release. ([#199](https://github.com/codeninja55/go-radx/pull/199))

### Changed

- ORU conversion decodes OBX hex text and reports undecodable escapes. BIG-5 and GB 18030-2000 require `hl7v2.WithCharset`. ORM conversion preserves placer and filler roles in `Identifier.type`. ([#190](https://github.com/codeninja55/go-radx/pull/190))
- `radx` release archives for Linux, macOS, and Windows on amd64 and arm64 now bundle JPEG, JPEG-LS, JPEG 2000, and HTJ2K codecs. The release workflow verifies the packaged binaries on each target before creating a draft release. ([#189])
- **Breaking:** The C-GET and C-MOVE SCPs answer `0xC000` ("Sub-operations Complete - All yielding Failure") when
  every sub-operation failed. They answered `0xA702`. Both are Failure statuses. (#188)
- **Breaking:** The C-MOVE SCP opens the destination association for the first matched instance, not before the
  first match. A destination that does not open now counts every instance as a failed sub-operation and ends with a
  Failure status and those counts. Previously the SCP answered `0xA702` with no counts. A retrieve whose first
  instance needs a dedicated presentation context opens one association fewer. (#188)
- **Breaking:** `Association.Store`, the C-GET and C-MOVE sub-operations of the server, and `radx store` decompress
  lossless pixel data when the peer accepted no presentation context with the declared transfer syntax, and send it in
  an accepted uncompressed context (PS3.5 10.1). Previously the send failed. The caller's data set is unchanged.
  `dimse.WithStoreSentTransferSyntax` and the `transfer_syntax` field of each `radx store` result report the transfer
  syntax in use. Lossy pixel data still fails. The fallback uses a little-endian context only. A missing decoder,
  pixel data over the limit of `dimse.WithMaxDecompressedPixelData`, decoded frames that do not match the Image Pixel
  attributes, or encapsulated Pixel Data in a sequence item fails with the cause in `AssociationError.Err`. The human
  output of `radx store` names the transfer syntax in each line. ADR 0002 records the decision. (#188)
- **Breaking:** `Association.Store` returns `dimse.AssociationNoAcceptedContext` where it returned
  `dimse.AssociationNotEstablished` when no accepted presentation context matched. Update callers that test the
  error kind for this case. (#188)
- **Breaking:** `radx store` without `--transcode-to` now sends files with encapsulated pixel data unchanged.
  Previously those files failed. A peer that refuses the declared transfer syntax receives lossless pixel data
  decompressed, and a lossy file fails. If the Storage preset and
  dedicated presentation contexts together exceed 128 contexts, the batch exits with code `2` before opening an
  association. (#188)
- **Breaking:** `Association.Store` returns a `*dimse.ValidationError` before wire I/O when the declared transfer
  syntax and the form of Pixel Data disagree. Encapsulated pixel data with no declared transfer syntax previously
  went out when the selected context was encapsulated, and returned a `*dicom.ValueError` from the encoder when it
  was not. Pass the transfer syntax of the data set with `dimse.WithStoreTransferSyntax`. (#188)
- **Breaking:** `Association.Store` and the C-GET sub-operations of the server skip encapsulated presentation
  contexts when the declared transfer syntax is absent or non-encapsulated, including for data sets without Pixel
  Data. Previously each selected the first accepted context for the SOP Class. A send that used an encapsulated
  context for a data set without Pixel Data now uses an accepted non-encapsulated context for the SOP Class. It
  returns `dimse.AssociationNoAcceptedContext` only when the peer accepted none. (#188)
- When an existing `dimse.GetHandler` or `dimse.MoveHandler` yields an instance with encapsulated pixel data, the
  server counts one failed sub-operation and continues the retrieve. (#188)
- The repository holds the shared configuration of graft, a CLI that indexes the code into a local graph for coding
  agents: a Claude Code skill, hooks and a status line, the MCP server entries, and a section in `AGENTS.md`. The
  graph cache `graft/` is ignored by git. This changes no Go code. (#187)

### Fixed

- The DICOM writer preserves a trailing space on an unchanged File Meta UID after a data set edit. Edited UIDs use standard padding. ([#198](https://github.com/codeninja55/go-radx/pull/198))
- The DICOM reader preserves compressed pixel fragments in icon images inside sequences.
  `radx transcode` rejects syntax changes that would label those fragments with the wrong codec.
  ([#195](https://github.com/codeninja55/go-radx/pull/195))
- `radx scp` rejects duplicate instances across transfer syntaxes and concurrent associations.
  It preserves the first stored file. ([#195](https://github.com/codeninja55/go-radx/pull/195))
- The Move SCP closes the destination transport if association release fails, including when the destination does
  not answer before the release timeout. (#188)
- A read on a DIMSE connection that its context ends inside a PDU keeps the bytes it took, and the next read
  continues that PDU. Before, the next read started inside the PDU and the association failed, or a close inside a
  PDU read as a clean end. This affects a cancel of a C-FIND, C-GET or C-MOVE on both sides. (#191)
- The C-FIND and C-MOVE SCPs wait for their cancel reader before the final response, so the reader cannot take the
  next message of the peer, such as its A-RELEASE-RQ. A C-CANCEL-RQ that is partly received when a count or the
  matches end gets the Cancel status. (#191)
- The C-MOVE SCP remembers a permanent A-ASSOCIATE-RJ for the proposal that got it. It proposes a pair that the
  destination has not seen, also after the destination rejected the Storage preset alone, and it does not propose a
  rejected pair again for each later instance. (#191)
- The C-GET and C-MOVE SCPs decide the final status from counts wider than 16 bits. A retrieve with 65,536 failed
  sub-operations answered Success, because the failed count wrapped to zero. A response now carries 65,535 for a
  count above that value. (#188)

## [0.14.0] - 2026-12-16

### Added

- `dicom.DataSet.EncapsulatedDocument` returns the document of an Encapsulated Document instance, for example an
  Encapsulated PDF, with its MIME type and a length state. A writer pads a document of odd length with one NULL byte,
  and Encapsulated Document Length `(0042,0015)` is optional. The method removes the pad byte only when that element
  proves it: the stored length is even, the element equals the stored length less one, and the last byte is NULL. In
  every other case it returns the value as stored and reports `EncapsulatedLengthAbsent` or
  `EncapsulatedLengthDisagrees`. An absent or unloadable document, or a value that is not a byte value, is a
  `*ValueError`. (#183)
- `pdftext` module: a new module, `github.com/codeninja55/go-radx/pdftext`, extracts the text of a PDF page by page.
  Each page has a status ("text", "partial", "no text" or "unreadable"), and each call has limits on document size,
  pages, extracted text, decoded stream size and time. The module is separate from the root module, so a user of the
  root module gets no new dependency. It needs Go 1.27.3. Its engine is `github.com/giraffesyo/pdf`. It does not run
  OCR. Its first release is the tag `pdftext/v0.1.0`. (#183)
- `pdftext`: `Document.Damaged` is also true when the last 1,024 bytes of a PDF do not hold the end of a PDF: the
  `startxref` keyword, a number and the `%%EOF` marker. A PDF that is cut can open with no report from the engine and
  read as pages with no text. Bytes after the marker, such as the pad byte of a DICOM value, do not set the field.
  (#184)

### Changed

- The release workflow names the `radx` tag for GoReleaser. A tag of a nested library module (`pdftext/vX.Y.Z`) on
  or near a commit no longer changes the version that GoReleaser selects. (#183)

## [0.13.0] - 2026-12-16

### Added

- `dicom.DataSet.ReplaceStudyInstanceUID` changes the top-level Study Instance UID `(0020,000D)` only and leaves
  every other element as received, including each nested study reference that holds the same value. It returns the
  stored element as the previous value, in the form `AppendOriginalAttributes` accepts, and returns an empty record
  when the replacement equals the stored value. An absent, empty, multi-valued or unloadable Study Instance UID, or a
  replacement that is not a conformant UID, is a `*ValueError`, and the data set is unmodified. `ReplaceUIDs`
  remains the operation that replaces a UID at every nesting level. (#180)

### Changed

- The pinned toolchain moves from Go 1.27.4 to Go 1.27.5, which fixes four standard library advisories that
  `govulncheck` reports in `encoding/json` and `net/http`. The minimum supported Go stays 1.26.4. (#181)

### Fixed

- `dicom.DataSet.ReplaceUIDs` and `dicom.File.ReplaceUIDs` now match a UID that is stored with more than one trailing
  NULL pad byte. The reader removes one pad byte, so a value from a non-conformant writer kept the others, did not
  match its key, and was not replaced. Trailing NULL and SPACE padding is ignored when a value is looked up. (#180)

## [0.12.0] - 2026-12-06

### Added

- `dimse.WithMaxElementLen`, `dimse.WithMaxMessageBytes(int64)` and `dimse.WithMaxInflatedBytes(int64)` set the
  per-element, per-message and inflated-size receive limits of an AE, for its server and its outbound associations
  alike; defaults are unchanged (256 MiB, 2 GiB and 4 GiB), and `NewAE` rejects an invalid combination. A message
  limit set below 4 GiB also bounds the inflated size of a Deflated data set unless `WithMaxInflatedBytes` is set. A
  server answers a C-STORE refused by the element or inflated limit with 0xA700 and keeps the association; a message
  over the message limit still ends it with an A-ABORT. `ProtocolError` now unwraps to its cause, so `errors.As`
  reaches a `*dicom.LimitExceededError`. (#173)
- `dicom.DataSet.ReplaceUIDs` and `dicom.File.ReplaceUIDs` replace UIDs from a caller-supplied map at every
  nesting level, validate each replacement before any change, keep the File Meta SOP identity in step, and return
  the previous values as PS3.3 C.12.1.1.9 defines the Modified Attributes Sequence item.
  `dicom.DataSet.AppendOriginalAttributes` records them as a new Original Attributes Sequence (0400,0561) item
  and preserves existing items. (#162)
- `dicomweb.Client.StoreFiles` / `StoreFilesToStudy` post `*dicom.File` values over STOW-RS, each encoded in its
  own File Meta transfer syntax, so an instance read in a compressed transfer syntax is stored with its fragment
  stream unchanged; a File Meta that names a different instance than the data set is rejected before anything
  is sent. `StoreEncoded` / `StoreEncodedToStudy` post pre-encoded Part 10 objects byte for byte. (#161)

- `radx render` exports pixel frames to PNG or PPM through `dicom.RenderFrame` (dcm2pnm family):
  `--output-dir`, `--image-format png|ppm`, `--frame`/`--all-frames`, `-R`; atomic per-frame writes,
  fail-closed on a pixel-less object, an unsupported photometric interpretation, or a codec this build
  cannot decode. Moves the dcm2pnm row to PARTIAL (TIFF/BMP/JPEG output and img2dcm import remain). (#158)
- `dicomweb.InstanceStoreBackend` is an optional STOW-RS server backend interface that receives each posted
  `application/dicom` part as a `PostedInstance`: the decoded file with its File Meta, the transfer syntax, and
  the byte-exact Part 10 object, so a backend can store a compressed instance unchanged. Backends that implement
  only `StoreBackend` are unaffected. The server refuses one posted instance with Failure Reason 0xC000, and still
  stores the others in the request, when two DICOM parsers could read it as different objects: a repeated or
  out-of-order tag in the File Meta group or the top-level data set, a File Meta group whose end is ambiguous, a
  File Meta that names another instance than the data set, or a SOP Class, SOP Instance or Study Instance UID that
  holds more than one value. The new read option `dicom.WithTagOrderViolations` reports the repeated, out-of-order
  and misplaced tags of a read without changing what the read returns. (#164)
- The user-facing CLI reference (`docs/reference/cli.md`, `servers.md`) now documents `radx transcode`,
  `compose`, `render`, the DIMSE TLS flag group, and `serve dimse`, and the corrected served-FHIR-interaction
  lists (update/patch/delete, search depth, batch). (#158)

- `radx transcode` rewrites a Part 10 file's transfer syntax through the `dicom.Transcode` + `File.SetPixelData`
  seam (`--to` accepts a UID or keyword, `--output-dir`/`--in-place`, `-R`; atomic temp-and-rename; pixel-less
  meta rewrite; same-syntax passthrough is a byte-exact copy; unsupported encode targets fail closed). Closes
  the dcmcrle/dcmdrle rows and moves dcmconv/dcmdjpeg/dcmcjpls to their remaining named gaps. (#157)
- TLS on the DIMSE network commands: `--tls` with `--tls-ca`, mutual-TLS `--tls-cert`/`--tls-key`, and a
  loudly-warned `--tls-skip-verify` (mutually exclusive with `--tls-ca`) across echo/store/find/get/move, plus
  a `radx scp` TLS listener. Verification is on by default; the 1.2 floor is enforced by the library. (#157)
- `radx serve dimse`: a Query/Retrieve SCP archive mounting C-GET and C-MOVE over the object store and
  catalogue behind an explicit `WithDIMSERetrieve()` opt-in (existing role embedders do not gain retrieve on
  upgrade). Retrieve enforces a valued unique key per level (an under-specified retrieve fails 0xA900 rather
  than streaming the archive), honours UID-list and unindexed match keys, and exposes a static
  `--move-destination AET=host:port` table. (#157)
- `radx compose` builds a Part 10 file from PS3.18 Annex F JSON (`dicomweb.UnmarshalJSON`), deriving File Meta
  from the dataset with SOP/Study/Series UIDs minted only where absent; `--transfer-syntax` UID/keyword,
  `--overwrite` guard, stdin via `-`, hostile inputs fail closed. Closes the json2dcm row. (#157)

- FHIR batch at the base endpoint: a `POST [base]` transaction Bundle of type `batch` now executes entry by
  entry, each entry dispatched through the same per-interaction pipeline as a standalone request (release
  validation, conditional headers, whitelist gating, version-store CAS), so a validation-rejected entry
  fails independently without rolling back its siblings. The batch-response carries per-entry status, the
  read/search resource, `location`, `etag`, `lastModified`, and an OperationOutcome on failure; PATCH
  entries, path canonicalisation, and a 500-entry cap are handled. Both CapabilityStatements advertise
  batch. (#156)
- FHIR primitive lexical validation for `date`/`dateTime`/`time`/`instant` (official R4/R5 regexes, offset
  required with a time and forbidden without one, calendar-valid dates) and required-element presence
  validation inside backbone elements at every depth, generated for both releases. (#156)

- DICOMweb completion increments: Retrieve Capabilities (OPTIONS on the service root, PS3.18 8.9 WADL,
  server and `Client.Capabilities`); opt-in bounded HTTP retry (`WithRetry`, idempotent requests only,
  transient statuses 500/502/503/504 plus Retry-After-honouring 429/503 with overflow clamping); byte-range
  retrieval on bulk-data references (`ResolveBulkDataURIRange` with an explicit open-ended form so
  `bytes=0-0` is expressible); and auto-paginating QIDO-RS search (`SearchStudiesAll`/`SearchSeriesAll`/
  `SearchInstancesAll` with quote-aware Warning-299 semantics, empty-page termination matching the
  reference's `get_remaining`, non-advancing-origin fail-fast, and single-page `...Page` variants surfacing
  the truncation signal). The DICOMweb matrix moves to 48 MET / 7 PARTIAL / 18 NOT-MET / 2 N-A; aggregate
  275 MET / 45 PARTIAL / 79 NOT-MET / 15 N-A. (#155)

- Frame rendering to 8-bit consumer images: `dicom.RenderFrame` runs the PS3.3 C.11 grayscale pipeline
  (modality LUT, then VOI LUT table / window / padding-aware min-max auto-stretch, MONOCHROME1 inverted) and
  the colour paths (palette expansion, RGB and YBR conversion) over a decoded frame, with an `EncodePPM`
  writer (PNG needs only the stdlib). VOI precedence matches `ApplyVOILUT` (table wins over Window
  Center/Width); the auto-stretch excludes Pixel Padding Value per PS3.3 C.7.5.1.1.2; 16-bit stored values
  are masked and sign-extended from BitsStored/HighBit; an unusable Window Width degrades to the
  auto-stretch; non-8-bit colour frames fail closed. (#154)

### Changed

- The conformance statements and parity matrices are brought up to date with #159, #160, #161, #162, #163, #164,
  #165, #167, #172, #173 and #174: tolerant DS/IS reads and the UN undefined-length sequence, bounded allocation for
  unverifiable declared lengths, UID replacement with the Original Attributes record, the STOW-RS client forms,
  posted-object backend and 409 status, FHIR marshal by value, the DIMSE fault responses, receive limits, panic
  recovery and over-limit A-ASSOCIATE-RJ, and the retired Group Length recompute on write. Evidence citations that
  these changes moved are corrected. The statement on bounds-checked lengths now covers value, sequence and PDU
  lengths in the reader. No row changes status; the aggregate stays 281 MET / 44 PARTIAL / 74 NOT-MET / 15 N-A across
  414 rows. (#178)
- The toolchain every CI job builds with moves from Go 1.26.4 to Go 1.27.4, and golangci-lint from 2.12.2 to
  2.15.0. The minimum supported Go stays 1.26.4 (the `go` directive), and a new `min-go` CI job builds and tests
  on exactly that version. The codec job no longer puts unrelated system libraries on its library path. (#175)
- The project's instruction file now states "tolerance over strictness" as its first critical constraint: do not
  be strict by default, fail gracefully with errors, and let through as much input as is reasonable, without
  guessing or silently changing a value. `AGENTS.md` is now the file and `CLAUDE.md` a symlink to it. (#176)

- The dicom parity matrix's ISO 2022 row is restored to MET: the per-item charset-in-sequences behaviour
  flagged as untested by the 2026-07-04 re-verification is now covered by reader tests (item-scoped
  (0008,0005) override applied inside the item, not leaked to siblings or top level). Aggregate is
  271 MET / 44 PARTIAL / 84 NOT-MET / 15 N-A. (#154)

- Parity matrices re-verified against main @ c1b839d (stratified sample of 47 MET rows plus a full
  pressure-test of all 128 PARTIAL/NOT-MET rows, every change adversarially confirmed): one dicom row
  downgraded MET to PARTIAL (per-item charset in sequences implemented but untested), two cli rows upgraded
  NOT-MET to PARTIAL (dcmconv and dcm2xml, stale since the #121 transcode and #136 PS3.19 XML codec
  increments), stale notes corrected in cli.md (storescu `--transcode-to`, dcm2pnm rendering pipeline,
  xml2dcm evidence, both Summary top-gap entries) and dimse.md (N-EVENT-REPORT receive is a general SCP via
  `NEventReportHandler`), and a fhir.md evidence miscount fixed (workflow resource set is 6 types, not 8).
  Aggregate is now 270 MET / 45 PARTIAL / 84 NOT-MET / 15 N-A across 414 rows. (#150)
- Modern Go idiom sweep across the non-generated packages: all 204 `errors.As` call sites now use Go 1.26's
  `errors.AsType[T]` (cmd/radx's exit-code type switch gains an unexported `isA[T]` helper); the ten
  adjacent `Add(1)`+`go`+`Done` goroutine spawns use Go 1.25's `WaitGroup.Go` (the five trackConn-pattern
  sites keep explicit `Add` because they deliberately count connections under the server mutex before the
  goroutine exists); seven single-pass `strings.Split` loops use Go 1.24's `strings.SplitSeq`. No
  behavioural change; generated FHIR trees untouched. (#151)
- DICOM decode and encode value paths no longer copy every binary value field twice: the decode path hands
  its owned read buffer straight to the value (public `NewBytes` still copies), and the encode helpers read
  the internal slices instead of the copy-returning accessors. Measured: reading a file whose pixel data
  dominates allocates half of what it did (16.8 MB to 8.4 MB per op on the 8 MiB benchmark fixture), and
  encoding a ~2 MB dataset drops from 2.1 MB to 2.3 KB allocated per op with a 95% time reduction. Byte
  output is unchanged (round-trip and mutation-harness suites are the oracle). (#152)
- Comparative benchmark tables published from a full `mise run bench:compare` run (63 measured series,
  median of 7 samples, pinned Python peers), replacing the preliminary smoke-run numbers, and all four Go
  benchmark baselines re-recorded at the same commit so they carry the post-copy-elimination allocation
  profile. (#153)

### Fixed

- The DICOM reader accepts a DS or IS value with leading spaces, more than one trailing space, or an empty value
  in a multi-valued field, as PS3.5 Table 6.2-1 and §6.4 permit, and writes the value field back byte for byte.
  A value outside the lexical rules no longer fails the read: it keeps its text, `GetDecimal` and the numeric
  accessors report no value, and the new `Decimals.Validate` and `DataSet.ValidateValues` report it by tag and
  VR. `Decimal.IsValid` reports whether a value carries a number; the DICOM JSON and XML encoders reject a DS or
  IS value that does not, and a value over the 16-byte cap or outside the DS repertoire is never parsed. (#159)
- `fhir.MarshalSummary` no longer fails on Go 1.27 with `splice read key: unexpected end of JSON input` for a
  resource without a `meta` element: the SUBSETTED tag was spliced into an object whose closing brace had not
  been written yet, which the Go 1.26 JSON decoder tolerated and the Go 1.27 decoder reports. (#170)
- `dicomweb.Client.Store` returns a `*StoreError` carrying the HTTP status when a 202 or 409 response body is
  not a PS3.18 store response (a JSON error object, plain text, or nothing), instead of a generic parse error
  that lost the status. (#165)
- `TestRegressionDCM002Deflated` no longer fails on Go 1.27: it asserted that plaintext never appears in a
  deflated data set, which a stored DEFLATE block legitimately violates. It now checks that the main data set
  differs from the uncompressed encoding and inflates to exactly it. (#166)
- A FHIR resource marshalled by value (`json.Marshal(patient)`), or held by value in a map or an interface, now
  carries `resourceType` and its primitive `_field` siblings, the same as one marshalled by pointer: the
  generator emits `MarshalJSON` on the value receiver for every R4 and R5 resource. The allocation count of a
  marshal is unchanged; the bytes allocated grow by one copy of each resource. A direct call to `MarshalJSON` on a
  nil resource pointer now panics for every resource type, as for any value-receiver method; before, a resource
  type with no primitive `_field` sibling, such as `OperationOutcome`, returned an object that held only
  `resourceType`. `json.Marshal` of a nil pointer still writes `null`. (#167)
- The DICOM reader parses an explicit-VR element of VR UN with undefined length as a sequence whose items are
  Implicit VR Little Endian, as PS3.5 §6.2.2 requires, instead of failing the read. The writer re-emits the UN
  header and the implicit-VR items byte for byte, including inside a defined-length item. A value field that
  cannot be read in that form, such as one a non-conformant writer encoded in the data set's explicit-VR syntax,
  returns a `*ValueError` that names the UN element. Earlier releases read such a value in the file's transfer
  syntax. (#160)
- The DIMSE server answers a C-STORE whose data set cannot be decoded with a 0xC210 C-STORE-RSP (in the "Cannot
  understand" range; `dimse.StatusStoreDecodeFailure`) and keeps the association open, and sends an A-ABORT before it
  closes on any other message it cannot process, instead of closing the socket with no reply. A server whose handler
  does not store answers such a C-STORE with 0x0122 (SOP Class not supported), as it does for one it can decode.
  `dimse.WithErrorHandler` reports these faults to the application with the AE titles, SOP Class UID and Message ID
  only; a panic in the handler is recovered, and no call is admitted after `Shutdown` has returned. (#172)
- The DICOM writer recomputes a retired Group Length element (gggg,0000) in group 0008 or above from the elements
  of its group as they are encoded, so it stays consistent with the data set (PS3.5 §7.2) after a value changes
  length or the transfer syntax changes, including inside a sequence item. (#163)
- The DICOM reader allocates a value whose declared length it cannot check against the bytes remaining (a Deflated
  data set, or any stream without a known size) only as its bytes arrive, so a declared length alone no longer sizes
  an allocation. `ReadFile` checks a declared length against the file size before allocating. (#173)
- A panic in a DIMSE server handler, match iterator, negotiation hook or `tls.Config` callback no longer ends the
  process: a panicking C-STORE handler is answered with a 0xC211 C-STORE-RSP (`dimse.StatusStoreHandlerPanic`) and
  any other panic ends only its own association or connection. `dimse.WithErrorHandler` receives each recovered panic
  as a `*dimse.HandlerPanicError`; with no handler set, one log line names the panic value's type and the stack,
  never the value. An association over the `WithMaxAssociations` limit is answered with an A-ASSOCIATE-RJ
  (rejected-transient, local-limit-exceeded, PS3.8 Table 9-21) instead of a closed socket. (#174)
- The `server` FHIR role tests no longer fail on Go 1.27 with `daemon did not stop within 5s`: each test cleanup
  now closes the test client's idle connections before it waits for the daemon. (#171)

## [0.11.0] - 2026-06-21

### Added

- DIMSE additional Query/Retrieve information models and instance/frame-level retrieve, reusing the
  existing C-FIND/C-GET/C-MOVE machinery (PS3.4 Annex C.6.3, C.6.5, C.6.6). go-radx now admits the
  Patient/Study Only Q/R model (FIND/MOVE/GET, two-level PATIENT/STUDY), the Composite Instance Root
  Retrieve model (MOVE/GET, IMAGE and the new FRAME level), and the Composite Instance Retrieve Without
  Bulk Data model (GET, IMAGE) as both SCU and SCP. A new `dimse.QueryLevelFrame` carries the
  `(0008,0052)` keyword `FRAME` for single-frame extraction from a multi-frame instance; frame selection
  rides the caller's Simple Frame List `(0008,1161)`, Calculated Frame List `(0008,1162)`, or Time Range
  `(0008,1163)` identifier attributes. Each model is admitted by the SCU preflight and the SCP context
  validation, and a new per-model level check (`validateModelLevel`) fails closed before any wire I/O when
  a caller names a Query/Retrieve Level the model does not define (e.g. a Composite Instance Root retrieve
  at STUDY level). Callers name a model in `WithQueryModel(...)` using the exported SOP Class UID aliases
  (`PatientStudyOnlyQueryRetrieveInformationModelFind`/`Move`/`Get`,
  `CompositeInstanceRootRetrieveInformationModelMove`/`Get`, `CompositeInstanceRetrieveWithoutBulkDataGet`)
  and negotiate them with the new `dimse.ExtendedQueryRetrieveContexts()` preset. SCU-to-SCP loopback tests
  cover a Patient/Study Only C-FIND and a Composite Instance Root C-GET at the IMAGE and FRAME levels.
  Unified Procedure Step (UPS) remains deferred to a later increment.
- DIMSE MPPS SCP and Storage Commitment SCP, both plugging into the DIMSE-N SCP dispatch substrate to
  bring those two service classes to both-role parity with pynetdicom (PS3.4 Annex F, Annex J).
  `dimse.MPPSProvider` (an `NCreateHandler` and `NSetHandler`) answers the Modality Performed Procedure
  Step N-CREATE that opens a step `IN PROGRESS` and the N-SET that advances it to `COMPLETED`/`DISCONTINUED`,
  enforcing the pynetdicom MPPS SCP rules — a mandatory Affected SOP Instance UID and `IN PROGRESS`
  Performed Procedure Step Status on N-CREATE, and the one-way IN PROGRESS to a final state transition on
  N-SET (an N-SET against an unknown or already-final step is refused, never laundered into success).
  Persistence is delegated to an `MPPSStore` interface with an in-memory `MemoryMPPSStore` default.
  `dimse.StorageCommitmentProvider` (an `NActionHandler`) answers the Storage Commitment Push Model
  N-ACTION "Request Storage Commitment" (action type 1) targeting the well-known SOP Instance, decides
  per-instance commitment through a `CommitmentDecider` hook (with a `CommitAllPresent` default), and then
  reports the outcome to the SCU with an N-EVENT-REPORT on the same association (event type 1 when every
  instance committed, event type 2 with the Failed SOP Sequence and per-instance Failure Reasons when one
  or more failed). The same-association report is sent through a new `NActionReporter`/`NReportSender`
  extension to the SCP dispatch substrate. SCU-to-SCP loopback tests cover the MPPS create-then-set-to-
  completed round trip, the invalid-transition rejection, and the Storage Commitment success and
  partial-failure reports. Patient/procedure-step attributes carried in the N-CREATE/N-SET/N-ACTION data
  sets are never logged (PRD §9.1).
- FHIR server-role search depth: `Bundle.link` paging, `_include`/`_revinclude`, and one-hop chained
  parameters on `search-type` (`server/fhir_search.go`, `server/fhir_search_params.go`). Searchset
  Bundles now carry `self`/`next`/`prev` links over a `_count` page size and an `_offset` cursor the
  `next` link round-trips (`_count` defaults to 50, clamped to 200; `total` reports the full match
  count across pages; the last page carries no `next` link), matching FHIR R5 `http.html#paging`.
  `_include`/`_revinclude` resolve one level deep into `entry.search.mode=include` entries (matches
  excluded, duplicates dropped), and a one-hop chained parameter
  (`Observation?subject:Patient.name=...` or the typeless `subject.name=...`) resolves against the
  configured `Repository` through a JSON-path `SearchParameter` registry covering the workflow
  references (FHIR R5 `search.html`). The base matching stays the `Repository`'s — the in-memory
  default now also matches reference parameters (`Observation?subject=Patient/1`), a production
  `Repository` matches any parameter. `:iterate` recursive include, `_has` reverse chaining, and
  multi-hop chains are out of scope and ignored, not errors. Error responses remain PHI-free
  `OperationOutcome`s and the search log line names the interaction and type only, never the query
  string. Exercised for R4 and R5 (`server/fhir_search_test.go`).
- DICOMweb `application/dicom+xml` metadata: the PS3.19 Native DICOM Model as the XML twin of the existing
  DICOM-JSON codec (`dicomweb/xml.go` `MarshalXML`/`UnmarshalXML`). The model serialises a dataset to the
  `<NativeDicomModel><DicomAttribute tag= vr= keyword=>` form with positional `Value`/`PersonName`/`Item`
  children and `InlineBinary`/`BulkData` references, and decodes it back to a value-equal dataset; it reuses
  the same dataset model, bulk-data locators, depth cap, and fail-closed value checks as the JSON codec, so
  the XML and JSON forms of one dataset carry identical content (PS3.18 §F, PS3.19 §A.1). WADO-RS metadata
  retrieval now content-negotiates the serialization: `Accept: application/dicom+xml` (or its
  `multipart/related` wrapper) returns a `multipart/related` body of Native DICOM Model parts, while an empty
  `Accept`, a wildcard, or `application/dicom+json` returns the JSON array unchanged. The client gains
  `RetrieveMetadataXML` alongside `RetrieveMetadata` (PS3.18 §8.7.3, §10.4.1.1.5).
- DICOMweb WADO-URI legacy URI service (PS3.18 §9): client and embeddable-server support for single-instance
  retrieval through the `?requestType=WADO&studyUID=&seriesUID=&objectUID=&contentType=` query form. The
  server recognises a `GET` carrying `requestType=WADO` and serves the identified object as the raw Part 10
  `application/dicom` response body (`dicomweb/wadouri.go` `handleWADOURI`); the client exposes
  `WADORetrieveInstance` and `WADORetrieveInstanceObject` (`dicomweb/wadouri_client.go`). Query parameters are
  validated fail-closed — a missing or malformed required parameter is `400`, an absent object is `404`, and a
  rendered consumer-format `contentType` (`image/*` and the other §9.5 media types) is answered `406` because
  rendering is out of scope. Only `contentType=application/dicom` is served.

- DIMSE-N N-GET and N-DELETE primitives and a DIMSE-N SCP dispatch substrate (pynetdicom `send_n_get`/
  `send_n_delete` and `evt.EVT_N_*` parity, PS3.7 §10.1.2 / §10.1.6). `(*dimse.Association).NGet` reads
  attributes of a managed SOP Instance, naming the wanted attributes through the Attribute Identifier List
  (0000,1005, VR AT) command-set element and returning the SCP's typed status with the returned attribute
  data set; `(*dimse.Association).NDelete` removes a managed SOP Instance. Both reference the target by the
  Requested SOP Class/Instance UID pair the DIMSE-N services use, fail closed before any wire I/O on missing
  references or an unestablished association, and surface a Failure-category status as in-band data rather
  than a Go error. The `dimse.Server` now routes all six DIMSE-N command fields to interface-segregated
  handler hooks (`NGetHandler`, `NDeleteHandler`, `NCreateHandler`, `NSetHandler`, `NActionHandler`,
  `NEventReportHandler`); a DIMSE-N request reaching a server with no handler for that operation is refused
  with a `StatusSOPClassNotSupported` response rather than aborting, the same interface-segregation contract
  as the DIMSE-C dispatch. N-GET and N-DELETE are served end to end (SCU primitive plus SCP serve-and-respond,
  exercised by an in-process SCU-to-SCP loopback test); the N-CREATE/N-SET/N-ACTION/N-EVENT-REPORT SCP hooks
  are the foundation substrate that the deferred MPPS SCP, Storage Commitment SCP, and UPS plug into.
- FHIR server-role write side: `update` (PUT), `patch` (PATCH), and `delete` (DELETE) with their
  conditional forms, replacing the prior `501` stubs (`server/fhir_write.go`, `server/fhir_jsonpatch.go`).
  `update` does a full-resource replace with resourceType/id integrity (`400` on a mismatch), release
  validation, version bump, and `If-Match` optimistic locking (`412` on a stale version), answering `200`
  for an existing resource or `201` for update-as-create (the FHIR and HAPI default; a PUT after a DELETE
  resurrects the resource). `patch` supports JSON Patch (RFC 6902, `application/json-patch+json`): the patch
  applies to the current version, the result is re-validated through the create gate and stored as the next
  version (`415` on the wrong content type, `422` on a non-applying patch); FHIRPath Patch is out of scope.
  `delete` appends a deletion version to the store so a later read is `410 Gone`, prior versions stay
  vread-able, and the history shows the deletion; it is idempotent (`200`/`204`, never `404`, per HAPI). The
  conditional forms (`PUT`/`PATCH`/`DELETE [type]?[search]`) resolve the criteria through the configured
  `Repository`'s search (zero/one/many → create-or-no-op/apply/`412`), as selective as that repository's
  search. The `Repository` interface gains `Update` and `Delete`; the audit hook emits `fhir.update`,
  `fhir.patch`, and `fhir.delete` events. Errors are PHI-free release `OperationOutcome`s throughout.
- DICOM private-block API and a private-creator dictionary (pydicom `private_block`/`private_creators`/
  `get_private_item` and `private_dictionaries` parity). `(*dicom.DataSet).PrivateBlock(group, creator,
  create)` resolves the private-creator element (gggg,0010-00FF) whose value matches `creator` and returns a
  typed `PrivateBlock` view of its reserved data elements (gggg, bb00-bbFF, where bb is the block number =
  the low byte of the creator element, per PS3.5 section 7.8.1); with `create=true` it reserves the lowest
  free block and writes the creator element. `PrivateCreators(group)` lists the creators in a group and
  `GetPrivateItem(group, offset, creator)` fetches a single private element. The block resolver handles
  creators stored as text or as raw bytes (UN/Implicit-VR reads). `dicom.LookupPrivate(creator, group,
  offset)` and `PrivateBlock.Lookup(offset)` resolve a private tag's VR/keyword/description through the
  private-creator dictionary; the lookup mechanism is complete and the seed is minimal and attributed (the
  pydicom illustrative "ACME 3.1" creator). Vendor catalogues (Siemens/GE/Philips) are deferred to a future
  `gdcmPrivateDict.xml` generator (no such source is vendored, so vendor tag meanings are not invented).
  Private blocks round-trip through encode/decode.
- DICOM Korean, Simplified Chinese, Thai, and bare half-width katakana Specific Character Sets (0008,0005),
  completing the pydicom `pydicom.charset` mapping parity for the previously unmapped repertoires. `ISO 2022
  IR 149` (Korean, KS X 1001) and `ISO 2022 IR 58` (Simplified Chinese, GB2312) are decoded as two-byte ISO
  2022 G1 code extensions (escapes `ESC $ ) C` and `ESC $ ) A`) backed by `golang.org/x/text/encoding/korean`
  (EUC-KR) and `.../simplifiedchinese` (GBK, the 8-bit superset of GB2312); contiguous high-byte runs are
  decoded as character pairs so a delimiter byte value inside a double-byte character is never mistaken for a
  PersonName separator. `ISO_IR 166` / `ISO 2022 IR 166` (Thai, TIS 620) is decoded via `.../charmap`
  (Windows-874, a TIS-620 superset) in both the bare GR form and the `ESC - T` G1 designation. Bare `ISO_IR
  13` (JIS X 0201 half-width katakana, bytes 0xA1-0xDF mapping to U+FF61-U+FF9F) is decoded standalone via
  `.../japanese` (Shift-JIS), complementing the existing `ISO 2022 IR 13` escape form. Verified against the
  PS3.5 Annex I.2 Korean and Annex K.2 Simplified Chinese worked PersonName examples and pydicom
  `test_charset.py` Thai and katakana vectors, decoding alphabetic/ideographic/phonetic component groups.
- DICOM overlay-plane and waveform extraction (pydicom `overlay_array`/`waveform_array` parity):
  `(*dicom.DataSet).OverlayArray(group)` unpacks the 1-bit-per-pixel overlay bitmap from a 60xx repeating
  group (6000, 6002, ... 60FE) into a dense row-major boolean plane, reading bits least-significant-first
  per PS3.5 section 8.1.2; `OverlayGroups()` lists the present groups. Retired embedded-in-pixel-data
  overlays (non-zero Overlay Bit Position) are rejected with a typed error rather than guessed at.
  `(*dicom.DataSet).WaveformArray(index, byteOrder)` decodes a Waveform Sequence multiplex group into a
  `[channel][sample]` real-unit matrix, applying the PS3.3 C.10.9 per-channel scaling
  `raw*ChannelSensitivity*ChannelSensitivityCorrectionFactor + ChannelBaseline`; `WaveformGroups()` counts
  the multiplex groups. Supports 8/16-bit samples, signed/unsigned (SS/US/SB/UB/MB) interpretation, and
  big- or little-endian sample words. Verified pixel-exact against the 484x484 MR-SIEMENS overlay fixture
  (323 set bits) and with synthetic datasets carrying known bitmaps and scaled samples.
- DICOM palette-colour LUT expansion and photometric colour-space conversion (the pydicom `apply_color_lut`
  and `convert_color_space` analogues). `dicom.ApplyColorLUT` expands a `PALETTE COLOR` frame to interleaved
  RGB through the Red/Green/Blue Palette Color Lookup Tables, honouring the descriptor's first-mapped-value
  offset, 8- and 16-bit entries, the two-entries-per-word packing, and the descriptor[0]=0 means 65536 rule
  (PS3.3 C.7.9, C.7.6.3.1.5; non-segmented path). `dicom.ConvertColorSpace` converts `YBR_FULL` <-> `RGB`
  and `YBR_FULL_422` -> `RGB`/`YBR_FULL` using the PS3.3 C.7.6.3.1.2 full-range equations, handling
  `PlanarConfiguration` 0 and 1; out-of-scope pairs (`YBR_PARTIAL_*`, ICT/RCT) fail closed with a typed error.
- DICOM pixel presentation pipeline (`dicom/lut.go`): `ApplyModalityLUT`, `ApplyVOILUT`, and `ApplyWindowing`
  turn stored pixel values into presentation values per PS3.3 §C.11, the pydicom `apply_modality_lut` /
  `apply_voi_lut` / `apply_windowing` analogues. The Modality LUT applies a `ModalityLUTSequence` table when
  present (it takes precedence) and otherwise a linear `RescaleSlope`/`RescaleIntercept` rescale to measured
  units such as Hounsfield (§C.11.1.1.2). The VOI stage applies a `VOILUTSequence` table when present and
  otherwise windowing, with the `VOILUTFunction` LINEAR (the default, one-LSB-shifted form), LINEAR_EXACT,
  and SIGMOID variants (§C.11.2.1.2 / §C.11.2.1.3) and indexed multi-pair `WindowCenter`/`WindowWidth`
  selection. Table paths honour the LUT Descriptor first-mapped value and clamp out-of-range inputs to the
  end entries (§C.11.1.1.1); LUT Data is read from US or OW. A non-positive window width is rejected fail-closed
  rather than emitting NaN/Inf into a displayed image.
- Deferred (lazy) reads of large element values: `ReadFile` with `dicom.WithDeferredValues(threshold)`
  records values above the threshold as re-openable placeholders and skips the bytes, keeping memory bounded
  on large objects (the pydicom `defer_size` analogue). The value loads on first access, with the byte window
  re-validated against the source - a shrunk, swapped, or unparseable file is a typed `DeferredLoadError`,
  never a wrong value. Deferral is rejected fail-closed for a generic `io.Reader` and for Deflated Explicit
  VR LE; accessors and the write path materialise transparently, and `WriteFile` materialises before
  truncating so an in-place round-trip cannot destroy its own source (#125).
- Wave 0 quick wins: C-CANCEL honoured during C-MOVE sub-operations (prompt terminal Cancel, in-flight
  store aborted, races classified honestly); the DICOMweb daemon role mounts the full WADO-RS retrieval
  surface (study/series/metadata/frames/bulkdata, backend faults 500 never 404, BulkDataURI attribute
  locators resolve exactly); HL7 `AsOMG` typed accessor; `radx find -W` Modality Worklist queries with
  PS3.4 K.6-1 SPS match-key routing (#122).
- FHIR server versioning: a version store behind the repository seam, vread and history-instance with
  correct entry request/response, absolute fullUrl, _count, ETag W/"versionId" + Last-Modified, If-Match
  preconditions (412/404), versioned create Location on the direct and transaction paths, server-side
  $validate, and a real `radx serve fhir` subcommand replacing the fail-closed stub. Conditional create
  (If-None-Exist) fails closed with a 400 not-supported OperationOutcome on both paths, closing the
  audit-flagged client-vs-own-server duplicate-create asymmetry (#120).
- Compressed Part 10 IO: `dicom.Read`/`ReadFile`/`DecodeDataSet` accept the recognised encapsulated
  transfer syntaxes, retaining the pixel stream verbatim (aggregate-capped, structurally validated) for
  byte-identical re-write; `File.SetPixelData` closes the dataset-level transcode loop, reconciling
  PlanarConfiguration, PhotometricInterpretation, NumberOfFrames, and lossy-compression bookkeeping with
  the decoded bytes; `radx store --transcode-to` decompress-on-send works, and `radx dump`/`radx modify`
  read compressed objects (#121).
- Optional data-modification audit hook (PRD §9.5, closes the issue #113 gap): `dicom.WithAudit` on the
  PS3.15 de-identification profile emits one `dicom.AuditEvent` per successful `Deidentify` listing the applied
  (tag, action) changes — tag coordinates and action names only, no values and no UIDs — and `server.WithAudit`
  on the daemon emits one `server.AuditEvent` per durably committed server-side write (DIMSE C-STORE, STOW-RS
  stored instance, FHIR create), with an `Outcome` field separating the clean stored-and-indexed write from the
  durably-stored-but-un-indexed warning state so a durable write is never unaudited. Events never carry
  attribute values (sentinel-tested) but the server-side events do carry object-identity UIDs, which are
  PHI-adjacent under PS3.15 — the audit sink warrants archive-grade access control. The default is no hook with
  a nil-comparison disabled cost (#123).
- Comparative benchmark harness `tools/bench-compare` (PRD §11.3): a uv-pinned Python environment (pydicom
  3.0.2 + pylibjpeg plugins, pynetdicom 3.0.4, python-hl7 0.4.5, fhir.resources 8.2.0) benchmarked against
  go-radx over the same vendored fixtures - DICOM decode and per-TS pixel codecs (user-facing path on both
  sides), DIMSE loopback C-STORE, HL7 v2 parse, FHIR Bundle round-trip. Results publish to
  `docs/conformance/benchmarks/comparative.md` via `mise run bench:compare`, with a manual-dispatch CI
  workflow and an advisory (non-gating) benchstat step on the existing benchmark job (#118).

- DICOMDIR file-set support in the `dicom` package, closing the documented v1 deferral: `OpenFileSet` parses a
  DICOMDIR and resolves the Directory Record Sequence into a typed Patient/Study/Series/Instance hierarchy with
  query (`Find`/`FindValues`) and member loading; `FileSetBuilder` builds and writes a new file-set (DICOMDIR plus
  members under conformant generated File IDs) from Part 10 files or in-memory datasets. Hostile offset links
  (cycles, out-of-range, misaligned) and root-escaping Referenced File IDs fail closed with typed errors;
  cross-validated both directions against dcmtk's `dcmmkdir` (#119).
- Reference-library parity matrices under `docs/conformance/parity/` — six audited matrices comparing each
  subsystem against its reference's documented public surface (DICOM vs pydicom + pylibjpeg, DIMSE vs
  pynetdicom, HL7 v2 vs python-hl7 with a HAPI catalogue stretch, FHIR vs fhir.resources + HAPI REST,
  DICOMweb vs dicomweb-client + PS3.18, CLI vs the dcmtk suite), with file:symbol evidence, S/M/L sizing on
  every non-MET row, and an aggregate `index.md` that schedules the gaps into build waves (#116).
- Credential-leak sweep `internal/credsweep` (`mise run cred-sweep`): synthetic credential sentinels driven
  through DIMSE user-identity, DICOMweb/FHIR REST Authorization, and the daemon auth middleware, with all
  four phisweep sinks scanned and a planted-leak canary - the first automated test of PRD §9.8 (#117).
- TLS-downgrade regression tests for MLLP, the DICOMweb and FHIR REST clients, and the daemon HTTP roles,
  each with a control proving the legacy TLS 1.1 fixture genuinely bites (#117).
- HL7 v2 python-hl7 floor close-out: the last four PARTIAL parity rows now ship as MET. `hl7v2.IsHL7`,
  `IsBatch`, and `IsFile` are cheap non-parsing format sniffs matching python-hl7's second-MSH/BHS/FHS
  detection. `hl7v2.SplitFile` flattens a batch or file buffer into individual `\r`-terminated messages,
  discarding FHS/BHS/FTS/BTS framing, the byte-level counterpart of python-hl7's `split_file`. A new
  `WithCharset` parse option decodes the input from a `golang.org/x/text/encoding` character set (for
  example ISO-8859-1 or Shift-JIS) to UTF-8 before parsing, matching `parse(lines, encoding=...)`; the
  ASCII structural delimiters decode unchanged. `WithAppMap` lets a caller supply a site-defined escape
  map to `Escape`/`Unescape` for the `\Zxxx\` application sequences §2.10 leaves to local agreement,
  matching python-hl7's `escape(field, app_map)`. Message content is never logged (PRD §9.1).

### Changed

- gosec joined the lint gate across all four configs; every production finding resolved with a real guard
  or a per-site `#nosec` naming the verified invariant. DICOM/DIMSE/DICOMweb binary writers now refuse
  values that would silently truncate a 16/32-bit wire length field, hostile wider-VR Image Pixel
  attributes are rejected rather than truncated into wrong frame geometry, and received DICOM files are
  written 0600 (#117).

### Documentation

- Refreshed the reference-library parity backlog (`docs/conformance/parity/`) to current `main`. Re-tallied
  every subsystem matrix from its actual status rows and reconciled the `index.md` aggregate to each matrix's
  own summary; the aggregate is now 414 rows / 271 MET / 42 PARTIAL / 86 NOT-MET / 15 N-A. The latest
  increments folded in are the DICOMweb XML/WADO-URI work, FHIR search depth (#137), MPPS/Storage-Commitment
  SCP (#138), the HL7 python-hl7 floor close-out (#146, floor now 31 MET / 0 PARTIAL), and the extended DIMSE
  Q/R models with instance/frame retrieve (#147). Updated the "reading the results" prose and the wave plan to
  mark waves 0-4 done or partly done while keeping the remaining work listed, and recorded the parity
  wind-down: the DICOMweb capabilities/client branch (#145, closed) and the FHIR transaction/batch branch were
  deliberately not landed, so their rows stay NOT-MET/PARTIAL by choice and the remaining waves are deferred.

### Fixed

- DICOM Implicit VR LE decode of the ambiguous dictionary placeholder VRs no longer corrupts binary value
  fields. PS3.6 marks tags such as Smallest Image Pixel Value, the LUT Descriptor, LUT Data, Overlay Data,
  and Waveform Data with ambiguous VRs (`US or SS`, `US or OW`, `US or SS or OW`, `OB or OW`); under Implicit
  VR LE the reader took the dictionary VR, and these placeholders previously fell through to the text decode
  arm, materialising as `*Strings` and splitting any value byte equal to `0x5C` (the backslash value
  delimiter). The decoder now materialises `US or SS` as 16-bit integers (`*Ints`, preserved unsigned;
  signedness is reinterpreted from context such as Pixel Representation) and the word/byte placeholders
  (`US or OW`, `US or SS or OW`, `OB or OW`) as lossless raw bytes (`*Bytes`), exactly as OW/OB. A 16-bit
  numeric tag read under Implicit VR LE is now readable through `GetInt`/`GetInts`, and palette-colour LUTs
  (whose descriptor is `US or SS`, data `US or OW`) decode under Implicit VR LE rather than failing. On
  Explicit VR write the placeholders resolve to a concrete, spec-valid VR so an implicit-to-explicit
  transcode emits a valid VR, not `UN`. `US or SS` resolves by the dataset's Pixel Representation
  (0028,0103): `SS` when it is `1` (two's-complement signed), else `US` (unsigned, also the default when the
  element is absent), so a signed value such as a Modality LUT Descriptor first-mapped `-1000` or a signed
  Pixel Padding Value keeps its signed semantics rather than being re-read as `64536`; the word placeholders
  resolve to `OW` (PS3.5 §6.2, §8.1.1).

- hl7v2 MLLP and the server HTTP roles enforced no TLS floor: a caller-pinned MinVersion of 1.0/1.1 took
  effect despite the documented TLS 1.2 contract. Both now clone-and-clamp like the DIMSE AE; HTTP roles
  also gain a ReadHeaderTimeout against slowloris peers (#117).

- Fuzz targets and benchmark baselines for the FHIR R5 decode / validate / summary hot paths (F1-P).
  `fhir/r5/fuzz_test.go` adds three Go native fuzz targets — `FuzzUnmarshalResource` (registry-dispatched decode),
  `FuzzValidate` (decode-then-validate, asserting no validation issue echoes a synthetic patient-data sentinel), and
  `FuzzValidateTypedResource` (a fuzzer-shaped typed `Patient`) — each guarding the never-panic and no-PHI-leak
  contracts (PRD §9.1, §9.3) over arbitrary, truncated, wrong-typed, and deeply nested input. Each target ships a
  version-controlled seed corpus under `fhir/r5/testdata/fuzz/<FuzzName>/` and is wired into the CI fuzz job
  (`mise run fuzz`), `timeout`-wrapped so a hang fails the build. A vendored, attributed, synthetic
  (no real PHI) malformed-FHIR corpus seeds the hostile-input space (`testdata/fhir/malformed/`, with a `SOURCE.md`
  documenting each fault class) — the first contribution to the Phase 4 hostile-input gate. Decode now maps a
  truncated payload to `io.ErrUnexpectedEOF` at every decode boundary (folding the standard library's "unexpected end
  of JSON input" syntax error and the decoder path's `io.EOF`/`io.ErrUnexpectedEOF`), distinct from a mid-buffer
  syntax fault; `TestUnmarshalTruncatedYieldsUnexpectedEOF` and `TestCorpusTruncationMapsToUnexpectedEOF` assert the
  contract explicitly. Benchmarks (`fhir/r5/bench_test.go`) cover marshal/unmarshal of a 200-entry searchset Bundle,
  `Validate` over the workflow set, and the five `_summary` modes, with a benchstat-comparable baseline recorded in
  `docs/conformance/benchmarks/fhir-baseline.txt` and run once per CI build (`mise run bench`). The fuzzing-posture
  and performance-baseline sections of `docs/conformance/fhir.md` document both.
- Vendored the official HL7 FHIR R4 `4.0.1` `StructureDefinition` / `ValueSet` definition bundle
  (`fhir/internal/gen/testdata/definitions/r4`, F1-N) mirroring the R5 vendoring discipline: a checksum-pinned
  `SHA256SUMS`, a `SOURCE.md` recording the download URL, version, build (`buildId` 9346c8cc45, 2019-11-01), and CC0
  license, and the shared `.gitattributes` binary pin (no git-lfs). A standalone CI step runs `shasum -c` over the R4
  and R5 manifests so a drifted bundle is a hard error, and the generator's loader load-verifies the R4 bundle
  (`TestLoadVendoredR4Bundle` loads 148 resources, 63 datatypes, 672 value sets, 495 code systems). The
  `fhir:refresh-r4` mise task re-downloads and re-checksums it; this is the load-only precursor to R4 code generation
  (M6b), which is not yet wired.
- A merge-blocking FHIR R5 conformance gate (M6 Increment 14, the M6a acceptance gate) that runs the official
  HL7 FHIR validator (`validator_cli.jar`, hapifhir/org.hl7.fhir.core, pinned to version `6.9.9` with a recorded
  SHA-256 in `tools/versions`) over the go-radx-generated workflow set — `Patient`, `Encounter`, `ServiceRequest`,
  `ImagingStudy`, `Observation`, `DiagnosticReport`, `OperationOutcome`, `CapabilityStatement`, and a `collection`
  `Bundle` that references them. `tools/fhir-conformance/fixtures` marshals a fully-populated instance of each
  resource through the generated `MarshalJSON`, and `tools/fhir-conformance/validate.sh` validates that JSON against
  FHIR R5 `5.0.0` (zero errors required), mirroring the DICOM conformance gate's skip-locally / fail-when-`CI=true`
  structure. The gate also validates a deliberately-invalid negative fixture
  (`tools/fhir-conformance/negative/invalid-observation.json`, an `Observation` missing the required `status`) and
  fails unless the validator rejects it, proving the gate bites. A new `fhir-conformance` CI job installs a JDK,
  downloads and SHA-256-verifies the pinned jar, and runs the gate; the `conformance:fhir` mise task runs it locally.
  A curated R5 example corpus (synthetic, no PHI) is vendored under `testdata/fhir/` with provenance and CC0
  attribution (`SOURCE.md`, `LICENSE-hl7-fhir.txt`), and `fhir/r5/corpus_test.go` keeps it load-bearing in the unit
  suite (decode, structural round-trip, and go-radx's own `Validate` with no errors).
- Wired every Phase 0 gate into the CI workflow so it runs on every push and pull request: `phi-sanity`
  (the PHI-default log sweep, `internal/phisweep`), `fuzz` (a bounded smoke run over all five fuzz targets —
  `FuzzRead`/`FuzzReadPixelDataFrom` in `dicom` and `FuzzReadPDU`/`FuzzDecodeAssociateAC`/`FuzzDecodePDV` in
  `dimse/pdu` — each wrapped in `timeout` so a hang fails the build rather than being skipped),
  `benchmark-baseline` (a run-once pass over the `dicom` benchmarks so the benchmark code and its committed
  baselines cannot rot), `conformance-drift` (`tools/conformance-drift`), `docs` (`mkdocs build --strict` on a
  pinned `mkdocs`/`mkdocs-material` toolchain recorded in `tools/versions`), and `tracked-binary-hygiene`
  (fails if a compiled binary is tracked under `cmd/`). Added matching `mise` tasks (`phi-sweep`, `fuzz`,
  `bench`) and updated the cross-cutting statement's "Gate enforcement status" to list the now-wired jobs,
  which run on every push and pull request but remain advisory (the `main` ruleset is still disabled).
- A conformance-drift check (`tools/conformance-drift`, run as `go test ./tools/conformance-drift/...`
  or `mise run conformance-drift`) and an mkdocs documentation site (`mkdocs.yml`, built with
  `mise run docs:build` / `mkdocs build --strict`) so the conformance statements cannot silently
  diverge from the code. The check verifies three drift classes against the code: the countable
  presentation-context preset claims in `docs/conformance/dicom.md` match the live `dimse` preset
  counts (preset existence is read from the `dimse` source via AST, with NOT-YET-SHIPPED presets
  asserted absent), every scaffold statement (`dicomweb`, `dimse`, `convert`, `cli-server`,
  `cross-cutting`) carries its NOT-YET-SHIPPED header banner, and every top-level public package in
  the documented stability set carries its `Stability:` godoc marker; table-driven self-tests prove
  each class is detected against temp fixtures without mutating the real docs. The strict mkdocs
  build fails on navigation drift. The cross-cutting statement's "Conformance-drift methodology" section
  documents the approach. Reconciled a documentation-only drift the check surfaced: the
  `AllStorageContexts()` Storage forwarding preset was named as shipped API in `docs/conformance/dicom.md`
  and `docs/reference/dimse.md` but is not implemented, and is now marked NOT YET SHIPPED.
- Formalized the pure-Go `go test -race ./...` unit-test run as a standing required gate and authored
  the cross-cutting conformance statement's "Concurrency and race posture" section. The section
  documents why `-race` is the pure-Go unit-test gate and intentionally does not extend to the cgo
  `codecs` job (synchronous per-call transcoders with no Go goroutines) or the container-bound
  `interop` matrix legs (where wire-protocol round-trip correctness, not in-process Go races, is the
  failure mode), and adds a per-server `-race` checklist enumerating the concurrent surfaces each
  server increment (`dimse.Server`, `dicomweb.Server`, the planned MLLP and FHIR servers, and the
  `cmd/radx` daemon composition root) must exercise. It records honestly a single intermittent
  `go test -race ./...` failure observed once on CI (commit `e2c12ab`) that did not reproduce in three
  local runs and is not yet root-caused, as a known risk flagged for M8 hardening. The `lint-test`
  race-test step's comment now points to this contract; no test logic changed.
- Aggregate coverage measurement with an enforced 80% floor (PRD §11.4) in the CI `lint-test` job.
  The race-test step now runs `mise run cover:check`, which writes a single merged profile with
  `go test -race -covermode=atomic -coverpkg=./... -coverprofile=coverage.out ./...` (scoped to the
  root module via `GOWORK=off`, so `cmd/radx` is gated by its own job) and fails the build via
  `tools/cover-check.sh` if the total drops below the floor. `-race` is preserved. The cross-cutting
  conformance statement's coverage section now documents the method and enumerates the critical paths
  (Part 10 reader, DIMSE association and DIMSE-C services, DICOMweb round-trips, cross-standard
  converters) that carry a higher 90% target.
- A root `go.work` workspace tying the library root module and the separate `cmd/radx` CLI module,
  and a `cmd-radx` CI job that builds, vets, lints, and pin-scans (`govulncheck@v1.3.0`) the CLI
  module on every push and pull request to `main`. The job runs with `GOWORK=off` so it gates the
  module against its own `go.mod`/`go.sum` as a downstream consumer would. The existing library jobs
  are unaffected because the `./...` pattern stops at the nested module boundary. `.claude/worktrees/`
  is now git-ignored. The build-and-module-layout sections of the cross-cutting and CLI/server
  conformance statements document the layout.
- Extended the CI `interop` job into a matrix over three legs — `dimse`, `dicomweb`, and `convert` —
  so the previously-uninvoked DICOMweb STOW/WADO and convert end-to-end interop tests now run against
  the pinned Orthanc image, closing the regression window where they compiled but no job ran them.
  Each leg invokes a `mise run interop:<leg>` task (a new `interop:convert` task joins the existing
  `interop:dimse`/`interop:dicomweb`), and a normally-skipped negative-control guard
  (`TestInteropGuardBrokenDICOMWebPathFails`, gated by `RADX_INTEROP_REGRESSION_GUARD`) proves the
  DICOMweb gate bites. The interop-matrix coverage section of the cross-cutting conformance statement
  now documents the matrix.
- Structured logging via `go.uber.org/zap` in a new root `logging` package: a `NewLogger`
  constructor, context injection (`WithContext`/`FromContext`, with a no-op fallback and no
  package global), and PHI-aware field helpers (`DICOMTag`, `HL7Field`, `FHIRPath`) that render
  DICOM/HL7/FHIR concepts by name and refuse raw patient values by construction. The PHI policy
  is documented in the CLI/server conformance statement.
- Root governance docs (`SECURITY.md`, `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`), a `README.md`
  declaring the pre-1.0 "everything experimental" stability posture, and a one-line stability
  marker in each top-level public package's godoc.
- DICOM data-layer fuzz targets for `dicom.Read` (Part 10 / dataset reader) and
  `dicom.ReadPixelDataFrom` (pixel reader, including the encapsulated path), plus
  version-controlled seed corpora for those and the existing DIMSE PDU targets.
- Library-wide PHI-default sanity sweep in a new `internal/phisweep` package
  (`go test ./internal/phisweep/`): it exercises representative DICOM and HL7 v2
  entry points at default verbosity over fixtures carrying synthetic PHI sentinel
  tokens and fails if any token surfaces in stdout, stderr, a returned error
  string, or the structured log. A deliberately-leaking negative case proves the
  sweep detects a planted leak in each sink. The swept sinks are documented in the
  CLI/server conformance statement.

#### DICOM benchmark baseline (Phase 0)

- Part 10 dataset decode (`BenchmarkReadFile`) and pure-Go RLE Lossless codec encode/decode
  benchmarks in the default build, plus per-transfer-syntax JPEG-family codec benchmarks
  behind the `dicom_openjpeg`, `dicom_libjpeg`, and `dicom_charls` build tags.
- Committed benchstat-comparable baselines under `docs/conformance/benchmarks/`, referenced
  from a performance section in the DICOM conformance statement.

#### DIMSE query/retrieve depth (M3) — [#36]

- C-FIND SCU iterator and SCP handler with dispatch routing and presentation-context guards.
- C-MOVE SCU iterator with sub-operation count tracking, and C-MOVE SCP that performs the
  third-AE sub-operation stores.
- C-FIND-RQ/RSP, C-MOVE-RSP, C-CANCEL-RQ command primitives and sub-operation count fields.
- C-FIND/C-MOVE/C-GET, worklist, procedure-step, and storage-commitment status tables and
  pending constants, plus query/retrieve/worklist/MPPS/storage-commitment presets.
- Per-association monotonic message-id allocator.
- C-FIND and C-MOVE interop gates against Orthanc and dcm4chee (under `//go:build interop`).

#### HL7 v2 typed-segment depth (M5) — [#34]

- Typed EVN, PV1, OBX, MSA, and ERR segments.
- `AckCode` acknowledgement-code enum.
- CWE extended to its six modelled components; XPN Degree component; XAD extended-address
  composite; typed-composite to-repetition renderers.
- Vendored HL7 v2 corpus and test harness, with a composite round-trip property test.

#### FHIR R5 generator (M6) — [#35]

- FHIR generator scaffold and `Release` constants.
- Vendored pinned HL7 FHIR R5 StructureDefinition bundle with fail-closed checksum
  verification.
- Raw StructureDefinition/ValueSet decode records, and a loader that indexes the verified
  R5 definition bundle (fail-closed on resource-less entries, unpinned required files,
  truncated bundles, and trailing garbage).
- The generator model / IR stage (`fhir/internal/gen/model`): a release-agnostic element-path
  tree built from a StructureDefinition snapshot, with backbone elements fully recursed and
  `contentReference` shapes resolved by grafting the referenced element's children onto the
  referencing node (the empty-backbone fix). Each element carries its cardinality, type set,
  binding strength and value-set reference, summary/modifier flags, and choice (`[x]`) grouping.
  Pinned by a golden snapshot test over the real R5 `Observation`/`Period`/`boolean` definitions
  (`go test ./fhir/internal/gen/model -update` to regenerate). Fails closed on a missing parent
  path or a dangling `contentReference`.
- The generator planner and emitter skeleton (`fhir/internal/gen/plan`, `fhir/internal/gen/emit`):
  a planner that maps FHIR names to idiomatic Go identifiers with deterministic collision resolution,
  decides pointer-versus-value-versus-slice per element (required scalars become pointers so a present
  `false`/`0` is distinguishable from absent, repeats become slices, `decimal` maps to `fhir.Decimal`),
  and deduplicates nested backbone types by shape rather than path; and a `text/template` plus
  `go/format` emitter producing `gofmt`-clean, byte-stable Go. The planner's decisions are pinned by a
  golden planned-model snapshot. The representative datatype `r5.Period` is generated end to end to
  prove the pipeline, with `go generate ./fhir/...` reproducing it byte-for-byte and a
  `TestRegenerationByteForByte` gate (wired into the `gen:verify` task) that fails on a hand edit, so
  "generated, never hand-edited" is a verifiable property.
- The resource identity API in the root `fhir` package: `Unmarshal[T]` peeks a payload's
  `resourceType` and verifies it matches `T` before decoding, returning `ErrResourceTypeMismatch` on a
  mismatch and the zero value (the FHIR-003 checked-decode fix); `As[T]` is a checked downcast that fails
  closed on a nil interface and a typed-nil pointer; and `UnmarshalResource` dispatches by `resourceType`
  through an `init`-populated factory registry, returning `ErrUnknownResourceType` for an absent, empty,
  or unregistered type. The registry is guarded by a read-write mutex and populated only from generated
  per-release `init()` via the exported `RegisterFactory` hook, which panics on a duplicate registration.
- Resource generation in the emitter: a generated resource emits a `ResourceType()` method and a
  `MarshalJSON` that always writes the `resourceType` constant — even for a zero value, never the empty
  string (the FHIR-004 fix) — plus a per-release `registry.go` whose `init()` registers each resource's
  factory. The representative resource `r5.Flag` is generated end to end to exercise the identity API and
  the registry, pinned by emitter golden tests and the byte-for-byte regeneration gate.
- Primitive types and the `_field` extension sibling: a shared `fhir.PrimitiveElement` (an `id` plus a
  raw-JSON `extension`) referenced by every generated release primitive, and a planner/emitter that pairs
  each true primitive element with its `_field` companion. A scalar primitive gains a
  `XxxElement *fhir.PrimitiveElement` field that round-trips through ordinary struct tags; a repeating
  primitive gains a `XxxElement []*fhir.PrimitiveElement` field and a generated `MarshalJSON`/`UnmarshalJSON`
  pair that null-aligns the value array and the `_field` array, so a partially-extended repeating primitive
  (`"given":["Jane","Q"]` / `"_given":[null,{"id":"x"}]`) lines up position-for-position on both marshal and
  unmarshal. The companion is emitted only for a true primitive — never for a complex field, a `[x]` choice,
  a backbone, or a `contentReference` boundary — so `contained`, `resource`, and `OperationOutcome.issue`
  carry no spurious sibling (the FHIR-005 fix), and `decimal` maps to `fhir.Decimal`, never `float64`
  (FHIR-009). The representative datatype `r5.HumanName` is generated end to end to exercise the scalar
  siblings, the null-aligned repeating siblings, and the no-sibling-on-complex rule, pinned by planner and
  emitter golden tests, the byte-for-byte regeneration gate, and root-package round-trip and null-alignment
  unit tests.
- The FHIR choice-type (`[x]`) machinery, replacing the planner stub that emitted each choice group as a single
  first-branch-typed field. Each `value[x]`-style group is now stored as one suffixed pointer field per branch
  (`ValueQuantity *Quantity`, `ValueString *FHIRString`, ...), and the generator emits a sealed value interface
  closed by an unexported marker method (`isObservationValue`), a `Value()` getter returning the set branch, and
  one `SetValueX` setter per branch that nils every sibling before storing the new branch, so the setter API never
  populates two branches at once (the FHIR-001 fix). Because each storage field is `omitempty`, a value built
  through the setters marshals exactly one suffixed key — the prototype's unsuffixed `*any` choice field that never
  round-tripped conformant JSON is gone (the FHIR-002 fix). The storage fields are exported because faithful JSON
  requires the codec to see each suffixed key; the mutual-exclusion invariant is enforced at the setter boundary,
  and the at-most-one cardinality of a choice group is checked by `Validate` in the choice-group validation
  increment. Primitive branches box through release primitive
  wrapper types generated into `fhir/r5/primitives.go` (`FHIRString`, `FHIRBoolean`, `FHIRDecimal`, ... one per
  primitive code), since a built-in scalar cannot carry the unexported marker; `FHIRDecimal` delegates its JSON to
  `fhir.Decimal` so the lexical form survives (FHIR-009). The full R5 tree is regenerated so every choice field
  across all resources uses the real machinery, pinned by planner and emitter golden tests (`Annotation`), the
  byte-for-byte regeneration gate (now covering `primitives.go`), and choice round-trip / mutual-exclusion unit
  tests (`fhir/r5/choice_test.go`).
- Required-binding enum generation (FHIR-013): every `required`-strength value-set binding on a `code` field now
  becomes a closed Go enum — a defined string type, a const set enumerated from the bound value set, a set-membership
  validator, a strict-by-default `ParseXxx`, and a strict `UnmarshalJSON` that rejects an out-of-set code at the JSON
  boundary with `fhir.ErrUnknownCode` (wrapped with the binding name and offending token, no PHI). `ParseXxx` is always
  strict; lenient retention is the opt-in alternative threaded as `fhir.DecodeLenient` through the boundary helper
  `fhir.DecodeCode` (a value, not a global toggle, so concurrent decodes never race). The generator enumerates a value
  set from the vendored bundle when it is extensional (inlined concepts) or names a vendored `CodeSystem` with complete
  content, applying `compose.exclude` rules; a value set defined intensionally by a `compose.include.filter`, drawing
  from an un-vendored external terminology (LOINC, UCUM, IETF/ISO registries), or composed from another value set is
  emitted as a documented not-inlined plain `code` string with a godoc reason — never a silently-empty const set. To
  feed that distinction the loader now captures `ValueSetInclude.Filter` (the property/op/value triple of an
  intensional include), pinned by a golden loader test. The empty-const-set invariant is enforced by a guard test
  (`TestNoEmptyRequiredBindingEnum`) that fails the build if any required-binding enum would ship enumerable-but-empty,
  and a binding the resolver claims inlineable but that yields no codes is downgraded to the not-inlined boundary. The
  full R5 tree is regenerated so every required-binding code field across all resources uses the real enum (a repeating
  binding becomes a slice of the enum, a single one a pointer, keeping the presence and `_field`-sibling rules intact),
  pinned by an emitter golden (`bindings.go.golden`), planner binding unit tests, the byte-for-byte regeneration gate
  (now covering `bindings.go`), and root-package and `fhir/r5/enum_test.go` decode/parse regressions.
- Bundle typed builders and reference integrity (FHIR-010, FHIR-011, FHIR-015). Hand-written per-release builders
  (`r5.NewSearchSet`, `r5.NewTransaction`, `r5.NewBatch`, `r5.NewDocument`, `r5.NewMessage`, `r5.NewCollection`) make the
  FHIR `bdl-*` invariants unrepresentable-when-wrong: each produces a Bundle of exactly one type and validates its
  invariants up front, rejecting a violating bundle with `r5.ErrInvalidBundle` (matchable with `errors.Is`) naming the
  offending entry index. `total` is set only by `NewSearchSet`; search metadata lives on `SearchEntry` so it cannot reach
  another type; `entry.request` is mandatory in every transaction/batch entry and `entry.response` is unrepresentable in a
  builder-produced transaction; a document's first entry must be a `Composition` and a message's a `MessageHeader`; and
  `fullUrl` values are unique across the bundle (the FHIR-010 fix for a prototype that set `total` for every type and
  enforced nothing). A nil or typed-nil first resource is rejected, never dereferenced. Bundles are
  build-once-then-immutable with no shared mutable builder state and no mutex, replacing the prototype's mutex-papered
  mutable helper (FHIR-015). The root `fhir` package gains the release-agnostic `IssueSeverity` type and its
  `Severity*` constants plus an `IsError` predicate. Reference resolution and integrity are hand-written per-release
  helpers on the generated types: `Bundle.Resolve` resolves an intra-bundle `fullUrl` or a `#id` contained fragment;
  `DomainResource.ResolveContained` returns an aggregate error naming the offending index when a contained slot is
  malformed rather than a silent miss (the FHIR-011 fix); and `Bundle.CheckReferenceIntegrity` walks every `Reference`
  in the bundle and its contained resources, aggregating each dangling local reference and each malformed contained
  resource into one `*r5.OperationOutcome` while leaving external absolute URLs alone. `OperationOutcome.HasErrors` and
  `OperationOutcome.Error` are nil-safe and report nothing for an all-information outcome. These builders and helpers are
  the one deliberate hand-written-per-release exception to "all generated"; they live outside the generated file set, so
  the byte-for-byte regeneration gate still reproduces the generated tree. Covered by `fhir/r5/bundle_builders_test.go`
  and `fhir/r5/reference_test.go` (one test per `bdl-*` rule, the FHIR-010/011 regressions, and the dangling/malformed
  aggregation), with the conformance statement's Bundle-semantics section filled in `docs/conformance/fhir.md`.
- Structural FHIR `Validate` engine (FHIR-007, FHIR-001, FHIR-013). The release-agnostic `fhir.Validate(r Resource)
  *fhir.OperationOutcome` checks any release's resource and reports every issue it finds in one pass: `resourceType`
  integrity, required-element presence by presence rather than truthiness (a present required `false` or `0` is a
  non-nil pointer and is never reported missing — the FHIR-007 behavioural fix for the prototype's `reflect.IsZero`
  bug), choice-group mutual exclusion (it counts the non-nil suffixed storage fields and flags a `[x]` group with more
  than one set, catching a direct two-field write the mutually-exclusive setters prevent — FHIR-001), and required
  value-set binding codes (an out-of-set code retained under lenient decode is surfaced against its closed enum —
  FHIR-013). The engine is data-driven by a generated per-resource validation descriptor
  (`fhir/r5/validation_descriptors.go`) that each release registers with the root engine at init time, keyed by
  `resourceType`, so the validation path takes no call-time metadata reflection: each descriptor carries the resource's
  required elements, choice groups, and required-binding codes as typed closures over the concrete resource. The Bundle
  `bdl-*` invariants and intra-Bundle reference integrity, which the `StructureDefinition` does not express, are
  hand-written per release (`fhir/r5/validate.go`) and composed into the Bundle descriptor's extra-check hook (`total`
  only on searchset/history, `entry.search` only on a searchset, the document/message first-entry type,
  transaction/batch request and response-bundle response presence, `fullUrl` uniqueness, then
  `CheckReferenceIntegrity`). The root `fhir`
  package gains the release-agnostic `OperationOutcome`/`OutcomeIssue`/`IssueType`/`BindingIssue` types and
  `RegisterValidationDescriptor`. `Validate` never panics on malformed or partial input and never leaks PHI: every issue
  names an element, a path, a resource type, or a code, never a patient value — proven by the `fhir/r5` PHI-sentinel
  test and by wiring a FHIR exercise into the library-wide PHI sweep (`internal/phisweep`). Two fuzz targets
  (`FuzzValidateNeverPanics`/`FuzzValidateTypedNeverPanics`) drive `Validate` over arbitrary decoded and typed
  resources.
  Covered by `fhir/validate_test.go`, `fhir/r5/validate_test.go`, `fhir/internal/gen/plan/descriptor_test.go`, and
  `fhir/internal/gen/emit/descriptor_golden_test.go`; the validation-contract section is filled in
  `docs/conformance/fhir.md`. The descriptor file regenerates byte-for-byte like the rest of the tree.
- FHIR `_summary` serialization and byte-stable JSON round-trip (FHIR-012). The release-agnostic
  `fhir.MarshalSummary(r Resource, mode SummaryMode)` serializes a resource under the five FHIR `_summary` modes —
  `SummaryFull` (identity), `SummaryTrue` (the `isSummary`, mandatory, and modifier elements), `SummaryText` (the
  narrative plus mandatory elements), `SummaryData` (everything but the narrative), and `SummaryCount` (a Bundle's
  `total` plus the mandatory elements so the count view stays a valid Bundle) — by marshalling in full and then dropping
  the top-level elements the mode excludes, preserving the
  canonical element order the resource's `MarshalJSON` produced (the filter walks the encoded object key-by-key and
  re-emits the kept keys in place, never re-sorting through a map; a primitive `_field` sibling is kept exactly when its
  value key is). When a mode drops any element it sets the FHIR `SUBSETTED` tag on `meta.tag`. A nil resource returns
  the new `fhir.ErrNilResource` sentinel rather than panicking (the FHIR-012 regression fix), and a resource with no
  registered summary descriptor is returned in full rather than guessing which elements to drop. Filtering is
  data-driven by a generated per-resource summary descriptor emitted into `fhir/r5/validation_descriptors.go` and
  registered with the root serialiser at init time (`fhir.RegisterSummaryDescriptor`, `fhir.SummaryDescriptor`/
  `fhir.SummaryElement`), so the serialization path takes no call-time metadata reflection: each descriptor carries
  every top-level wire key with its `isSummary`, mandatory, modifier, narrative, and Bundle-count flags, with a choice
  (`[x]`)
  group contributing one entry per suffixed branch key. Canonical FHIR JSON now round-trips byte-for-byte: the generated
  `UnmarshalJSON` lifts each `_field` sibling into its companion field and decodes the residual keys into the value
  struct, and the matching `MarshalJSON` re-emits the same canonical order (value fields in `StructureDefinition`
  snapshot order, then the scalar `_field` siblings). Covered by `fhir/summary_test.go`, `fhir/r5/summary_test.go`,
  `fhir/internal/gen/plan/descriptor_test.go`, and `fhir/internal/gen/emit/descriptor_golden_test.go`; the serialization
  section is filled in `docs/conformance/fhir.md`. The descriptor file regenerates byte-for-byte like the rest of the
  tree.
- Migrated the `convert` package and the M2 walking-skeleton end-to-end test off the hand-written FHIR R5 resources
  onto the generated supersets (M6 Increment 12). Dropped the generator exclusion that kept `ServiceRequest`,
  `DiagnosticReport`, `ImagingStudy`, and the `Identifier`/`Reference`/`Coding`/`CodeableConcept`/`CodeableReference`
  datatypes hand-written, deleted those hand-written files and their tests, and regenerated the faithful R5 shapes
  (every `StructureDefinition` field, choice fields via the sealed setters, required-binding `code` fields as closed
  enums, base members embedded). Re-pointed the converters (`ORMToServiceRequestR5`, `SRToDiagnosticReportR5`,
  `DICOMToImagingStudyR5`) at the generated types — `status`/`intent` now carry `RequestStatus`/`RequestIntent`/
  `DiagnosticReportStatus`/`ImagingStudyStatus` enums, `DiagnosticReport.effective[x]` is set through
  `SetEffectiveDateTime`, and the `unsignedInt` counts follow the generated `*int32` type — while preserving the
  UID-to-Identifier identity rule (a DICOM UID is never a `Reference.reference` URL). Moved the hand-written
  reference-resolution / integrity helpers into `fhir/r5/reference_integrity.go` so the generated `Reference` datatype
  can own `fhir/r5/reference.go`, and removed the now-redundant hand-written validation descriptors for the three
  workflow resources (the generator emits them). `TestSkeletonEndToEnd` stays green against the generated types.

- Conformance-statement scaffolds for DICOMweb, DIMSE, cross-standard conversion, and the CLI/server surface, each
  flagged as not yet shipped; resolved the dangling DICOMweb cross-reference in the DICOM statement; annotated the
  HL7 v2 and FHIR statements where they declared scope ahead of the implementation.
- Cross-cutting conformance statement (`docs/conformance/cross-cutting.md`) covering the engineering posture shared
  across every subsystem: supply chain, interop determinism, the interop matrix, build and module layout, coverage
  targets, concurrency posture, conformance-drift methodology, and governance. It links every per-subsystem statement
  and records an honest gate-enforcement note — CI runs on every push and pull request to `main` but is currently
  advisory, since the `main` branch ruleset is disabled — flagged as a known gap against the Phase 0 definition.

### Fixed

- Polymorphic decode of interface-typed resource fields. A field typed as the abstract FHIR `Resource`
  (`Bundle.entry.resource`, `Bundle.issues`, `Bundle.entry.response.outcome`, `Parameters.parameter.resource`, and the
  `DomainResource.contained` slice) previously failed to unmarshal — the generated `UnmarshalJSON` fell back to the
  standard codec, which cannot decode a resource object into the `fhir.Resource` interface, so decoding a searchset
  `Bundle` or any resource carrying `contained` resources errored. The generator now emits decode handling that lifts
  each such field out of the raw object and routes it through `fhir.UnmarshalResource` (resourceType peek then registry
  dispatch), so the value behind the interface is the correct concrete type, recoverable with `fhir.As[T]` or a type
  switch, and a multi-resource-type Bundle round-trips. A repeating field decodes through the new
  `fhir.UnmarshalResourceSlice`, which fails the whole decode (never a partial slice) when any element's `resourceType`
  is absent, empty, or unregistered; such a discriminator surfaces a clear `ErrUnknownResourceType` rather than a panic.
  The `docs/conformance/fhir.md` round-trip section and the `fhir/r5` corpus test, which had excluded the workflow
  Bundle from full decode round-trip as a known gap, are corrected now that the gap is closed.

### Removed

- Stopped tracking the compiled `cmd/radx/radx` binary and added it to `.gitignore`; the CLI
  is rebuilt on demand into an ignored path.

### Foundation (already on `main`)

- DICOM data layer: data elements, value representations, transfer syntaxes, and Part 10
  file-format read/write (M1).
- DIMSE base: A-ASSOCIATE negotiation, C-ECHO, and C-STORE over the upper-layer protocol.
- DICOMweb: WADO-RS, STOW-RS, and QIDO-RS client and server, with an Orthanc
  STOW-then-WADO interop gate.
- Thin HL7 v2 ORM parser for the walking skeleton.
- Minimal hand-written FHIR R5 resources (ImagingStudy, ServiceRequest, DiagnosticReport,
  shared datatypes).
- Cross-standard converter slice: DICOM to ImagingStudy, HL7 ORM to ServiceRequest, and
  DICOM SR to DiagnosticReport, with an end-to-end walking-skeleton proof.

### Security

- Pinned the Go toolchain to 1.26.4 to clear two standard-library advisories,
  `GO-2026-5039` (`net/textproto`) and `GO-2026-5037` (`crypto/x509`). ([#38])
- Pinned the `govulncheck` scanner to `v1.3.0` in the CI vulnerability job (was floating on
  `@latest`) so the scanner's analysis behaviour no longer drifts between runs; the vulnerability
  database stays live so a newly disclosed advisory still fails the gate. Reconciled the `cmd/radx`
  module's `go.mod` to Go 1.26.4 so every module and CI job runs the single pinned toolchain. The
  supply-chain section of the cross-cutting conformance statement now documents both pins.
- Pinned every reference tool and interop image the conformance and interop gates depend on, so a
  gate result is reproducible rather than dependent on whatever a runner pulls. The Orthanc and
  dcm4chee-arc testcontainers images are now pinned by immutable `@sha256:` digest (Orthanc was
  `:latest`; the dcm4chee-arc stack was tag-only). The `conformance` job pins `dicom3tools` to the
  exact Ubuntu archive version and `pydicom` to `3.0.2`. A new `tools/versions` manifest records
  every pin (including the FHIR `validator_cli.jar` mechanism, pinned to release `6.9.9` ahead of
  its Phase 1 gate), and a new `tools/pin-drift.sh` check — run as the `pin-drift` step of the
  `lint-test` job and via `mise run pin-drift` — fails CI if any reference floats back to an
  unpinned tag. The interop-determinism section of the cross-cutting conformance statement now
  documents the contract.

[Unreleased]: https://github.com/codeninja55/go-radx/compare/v0.14.0...HEAD
[0.14.0]: https://github.com/codeninja55/go-radx/compare/v0.13.0...v0.14.0
[0.13.0]: https://github.com/codeninja55/go-radx/compare/v0.12.0...v0.13.0
[0.12.0]: https://github.com/codeninja55/go-radx/compare/v0.11.0...v0.12.0
[0.11.0]: https://github.com/codeninja55/go-radx/releases/tag/v0.11.0
[#34]: https://github.com/codeninja55/go-radx/pull/34
[#35]: https://github.com/codeninja55/go-radx/pull/35
[#36]: https://github.com/codeninja55/go-radx/pull/36
[#38]: https://github.com/codeninja55/go-radx/pull/38
[#189]: https://github.com/codeninja55/go-radx/pull/189
