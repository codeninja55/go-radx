# Tasks

## 1. Selection rule and typed error

- [x] 1.1 Add a characterisation test in `dimse/store_compressed_test.go` that sends a data set read from
  `testdata/dicom/liver_j2k.dcm` with `Store` to the in-repository `Server`, with the Storage preset on both sides.
  Record the error type and whether the server received any P-DATA-TF. Verify: the test passes on the unchanged code and
  its comment states the observed error and the observed PDU count.
- [x] 1.2 Add table tests for the selection function in `dimse/store_select_test.go`: one row per scenario of the three
  selection requirements in `specs/dimse-store/spec.md`. Verify: `go test ./dimse -run StorageContextSelection` fails
  because the function does not exist.
- [x] 1.3 Add the unexported selection function and call it from `Association.contextForStorage`. Verify: the tests of
  1.2 pass and `mise run test:dimse` passes.
- [x] 1.4 Add `AssociationNoAcceptedContext`, its name, and the `SOPClassUID` and `TransferSyntax` fields to
  `dimse/errors.go`. Make `Store` return that kind for every result with no context. Update the existing tests that
  expect `AssociationNotEstablished` for that case. Verify: a test asserts the kind, both fields, and that the error
  text holds no element value of the data set.
- [x] 1.5 Add the exported `dicom` method that reports a recognised transfer syntax, with a test over all 16 known
  syntaxes and one unknown UID. Verify: `mise run test:dicom` passes.
- [x] 1.6 Add `WithStoreTransferSyntax` and the validation function of design decision 1 to `dimse/store.go`. Add one
  test per case: an unrecognised syntax, an encapsulated syntax with native pixel data, an uncompressed syntax with
  encapsulated pixel data, and encapsulated pixel data with no declared syntax. Update the test of 1.1 to the new error
  type. Verify: each test asserts a `*ValidationError`, that the server received no P-DATA-TF, and that the next
  operation on the association succeeds.
- [x] 1.7 Replace the two "deferred to a later increment" comments in `dimse/store.go` with a description of the rule.
  Verify: `go doc ./dimse Association.Store` names the option and the new error kind.

## 2. Dedicated presentation contexts

- [x] 2.1 Add tests in `dimse/presets_test.go` for `AddDedicatedContexts`: distinct pairs, duplicate pairs, an
  uncompressed pair, a pair for a SOP Class outside the base, identifiers odd and distinct, the base slice unchanged,
  and the error above 128 contexts. Verify: the tests fail because the function does not exist.
- [x] 2.2 Add `StorageSyntax` and `AddDedicatedContexts` to `dimse/presets.go`. Verify: the tests of 2.1 pass, and
  `TestDefaultTransferSyntaxesExactOrder` and `TestStorageContextsCount` pass unchanged.
- [x] 2.3 Add loopback tests that store `liver_j2k.dcm` and `MR_small_jpeg_ls_lossless.dcm` to a `Server` whose
  supported contexts include the compressed syntax. Verify: each test asserts the presentation context of the received
  C-STORE and that the received encapsulated pixel data equals the file's, byte for byte.
- [x] 2.4 Add a loopback test for a peer that supports only uncompressed syntaxes. Verify: the test asserts the kind
  `AssociationNoAcceptedContext`, that the server received no P-DATA-TF, and that a following C-STORE of an uncompressed
  data set on the same association succeeds.
- [x] 2.5 Add a test for a data set with no pixel data and an encapsulated declared syntax, with and without an exact
  context. Verify: the test asserts the selected context in both cases.
- [x] 2.6 Document the option, the function, the selection rule and the error kind in `docs/reference/dimse.md`, with
  one runnable example that stores a compressed file. Update the passage near line 700 that says the selection is
  deferred. Verify: the example compiles as a Go example test and `mise run docs:build` succeeds.

## 3. C-GET sub-operations

- [x] 3.1 Add `GetFileHandler` to `dimse/handler.go` and a failing loopback test: a requestor proposes a JPEG 2000
  Lossless Storage context with the Storage SCP role, and a file handler supplies `liver_j2k.dcm`. Verify: the test
  fails because the dispatcher does not call the interface.
- [x] 3.2 Route both handler shapes into one sub-operation loop in `dimse/get_scp.go`, make
  `getSubOperationStore.contextForStorage` call the selection function, and make the server report the C-GET capability
  for a handler that has only `GetFileHandler`. Verify: the test of 3.1 passes with byte-identical encapsulated pixel
  data, and the existing C-GET tests pass unchanged.
- [x] 3.3 Add a test for the scenario "C-GET requestor proposed uncompressed contexts only". Verify: the test asserts
  one failed and one completed sub-operation and a Warning final status.
- [x] 3.4 Call the validation function from `getSubOperationStore.send` before the selection. Add a test for the
  scenario "Handler supplies an instance that fails validation" over C-GET. Verify: the test asserts one failed and one
  completed sub-operation, and that the association is still open after the final response.
- [x] 3.5 Document `GetFileHandler` and the server configuration of design decision 7 in `docs/reference/dimse.md`.
  Verify: `mise run docs:build` succeeds.

## 4. C-MOVE sub-operations

- [x] 4.1 Add unit tests for the type that owns the destination association: no reopen for a known pair, one reopen for
  a new pair, the reopened association proposes every pair seen so far, a failed reopen leaves no association and the
  next instance tries again, and the end of the retrieve releases the current association. Verify: the tests fail
  because the type does not exist.
- [x] 4.2 Add the type in `dimse/move_scp.go` and move the deferred release into it. Verify: the tests of 4.1 pass and
  every existing test of the Move SCP passes unchanged, with `-race`.
- [x] 4.3 Add `MoveFileHandler` to `dimse/handler.go` and route both handler shapes into the one sub-operation loop of
  `serveMoveMessage`. Verify: a loopback test moves `liver_j2k.dcm` to a destination `Server` and asserts
  byte-identical encapsulated pixel data.
- [x] 4.4 Add loopback tests for the scenarios "A later instance needs another pair", "Uncompressed retrieve opens one
  association" and "Destination refuses the compressed transfer syntax". Verify: each test asserts the count of
  destination associations and the sub-operation counts of the final response.
- [x] 4.5 Add a test for the scenario "Handler supplies an instance that fails validation" over C-MOVE. Verify: the
  test asserts one failed and one completed sub-operation and that the destination received one instance.
- [x] 4.6 Add a loopback test that sends a C-CANCEL after the second destination association opened. Verify: the test
  asserts the Cancel status, the counts, and that the destination saw an A-RELEASE-RQ on both associations.
- [x] 4.7 Document `MoveFileHandler` and the reopen behaviour, with its bound on the count of associations, in
  `docs/reference/dimse.md`. Verify: `mise run docs:build` succeeds.

## 5. radx store

- [x] 5.1 Add failing tests in `cmd/radx/internal/command/store_test.go` for every scenario of
  `specs/cli-store/spec.md`, against the in-repository `Server`, each with its exit code. Verify: the tests fail on the
  unchanged command.
- [x] 5.2 Add the File Meta scan before `transferAll`, pass its pairs to `StoreCmd.associate` through
  `AddDedicatedContexts`, and map the error of that function to a usage error. Verify: the scenarios "Uncompressed
  batch proposes the preset only" and "More than 92 distinct compressed pairs" pass, and the association of "Mixed
  batch on one association" proposes one dedicated presentation context. That scenario passes in full after 5.3.
- [x] 5.3 Make `prepareForStore` pass a compressed file through when `--transcode-to` is empty, and pass
  `WithStoreTransferSyntax` from the worker. Verify: the scenario "JPEG 2000 file to a peer that accepts JPEG 2000"
  passes.
- [x] 5.4 Make the worker keep its association after an `AssociationNoAcceptedContext` error, and add the
  `--transcode-to` hint to the per-file message. Verify: the scenario "Peer accepts uncompressed transfer syntaxes
  only" passes, and a test asserts that the next file goes on the same association.
- [x] 5.5 Update the `--transcode-to` help text, the `store` section and the "semantics" note in
  `docs/reference/cli.md`, and the two code comments in `store.go` that describe the uncompressed transport. Verify:
  `radx store --help` matches the reference page and `mise run docs:build` succeeds.

## 6. Release notes and integration

- [x] 6.1 Update the transfer syntax tiers in `docs/conformance/dicom.md` to state that DIMSE sends the encapsulated
  syntaxes in a dedicated presentation context. Verify: `mise run docs:build` succeeds and the `DefaultTransferSyntaxes`
  literal in that page is unchanged.
- [x] 6.2 Add the entries to `CHANGELOG.md` under `[Unreleased]`: the additions, and the two breaking changes under
  their own heading. Verify: the file follows the Keep a Changelog headings that it already uses.
- [x] 6.3 Run the whole suite. Verify: `mise run cover` and `mise run lint` pass, and `go build -tags dicom_openjpeg
  ./...` passes where the codec library is installed.
- [x] 6.4 Create the three follow-up issues in Linear and name COR-160 in each: `radx scp` accepting compressed
  syntaxes, `radx get` proposing them, and a `StoreFile` wrapper. Verify: the pull request body lists the three keys.

## 7. Conformance with PS3.5 10.1

- [x] 7.1 Decompress lossless pixel data in `Store`, the Get SCP and the Move SCP when the peer accepted no exact
  context, and report the transfer syntax in use. Verify: the scenarios of the requirement "Lossless pixel data is
  decompressed when the peer accepted no exact context" pass.
- [x] 7.2 Report the transfer syntax in each `radx store` result. Verify: the scenario "Peer accepts uncompressed
  transfer syntaxes only, lossless file" passes.
- [x] 7.3 Record the decision in ADR 0002 and update the reference documents and `CHANGELOG.md`.
- [x] 7.4 Refuse to decompress a data set with encapsulated Pixel Data in a sequence item, and name the transfer
  syntax in the human output of `radx store`. Verify: the scenario "The pixel data cannot be decompressed" passes.
- [x] 7.5 Decompress in one pass that a context stops between frames, with a limit on the native pixel data of one
  instance. Verify: the scenarios "The decompressed pixel data is over the limit" and "The context ends during the
  decompression" pass.
- [x] 7.6 Run the DIMSE tests in the CI job that builds the JPEG, JPEG-LS and JPEG 2000 decoders.

## 8. Retrieve responses

- [x] 8.1 Send the Failed SOP Instance UID List in the final C-GET and C-MOVE responses. Verify: the scenario "One
  sub-operation fails" passes for both services.
- [x] 8.2 Add `RetrieveCounter` and report the remaining count in Pending responses. Verify: the scenarios "Handler
  supplies the total" and "Handler supplies no total" pass.
- [x] 8.3 Answer `0xC000` when every sub-operation failed, and open the destination association for the first
  instance. Verify: the scenario "Destination does not open" passes.
- [x] 8.4 Decide the final status from counts wider than 16 bits. Verify: the test
  `TestRetrieveStatusPastTheSixteenBitCounts` passes.
- [x] 8.5 Count before the Move SCP starts the matches, and read a C-CANCEL-RQ during the count of a C-GET. Verify:
  the tests `TestServeMoveCountsBeforeItStartsTheMatches` and `TestServeGetCancelDuringCountAnswersCancel` pass.
- [x] 8.6 Prefer a queued C-CANCEL-RQ over a ready match in the Move SCP. Verify: the test
  `TestNextMoveEventPrefersAQueuedCancel` passes.
- [x] 8.7 Keep the bytes of a PDU when a context ends its read, wait for the cancel reader before a final response,
  and finish a C-CANCEL-RQ that is partly received. Verify: the tests `TestConnReadResumesAPartlyReadPDU`,
  `TestServeGetCancelSplitAcrossTheEndOfTheCount` and `TestServeFindCancelSplitAcrossTheEndOfTheMatches` pass.
- [x] 8.8 Remember a permanent rejection of the destination for its proposal only. Verify: the tests
  `TestMoveDestinationProposesANewPairAfterARefusedPreset` and `TestMoveDestinationDoesNotProposeARefusedPairAgain`
  pass.

## Workflow follow-up

- Archive the change after the pull request merges.
- Tell the owner of COR-162 that `radx get` does not yet propose compressed syntaxes, so its retrieve leg needs
  DICOMweb WADO-RS or the follow-up issue.
