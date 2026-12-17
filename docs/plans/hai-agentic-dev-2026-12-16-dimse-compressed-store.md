# Send compressed data sets over DIMSE with a matching transfer syntax

Linear: COR-160
Spec: `openspec/changes/add-dimse-compressed-store/`
Decision record: `docs/adr/0001-no-silent-transcode-on-dimse-send.md`
Order: 1 -> 2 -> 3 -> 4 -> 5 -> 6

The six work groups land as ordered commit groups in one pull request. COR-160 is the only issue for the pull request.
Work group 6 creates three follow-up issues. No group has its own issue.

Terms from `UBIQUITOUS_LANGUAGE.md`: the declared transfer syntax is the transfer syntax that the caller states for a
data set it sends. A dedicated presentation context is a presentation context that proposes exactly one transfer
syntax.

Test rule for every group: test through the public API against the in-repository DIMSE server. Unit tests below that
level exist for two things only: the selection function, and the type that owns the destination association of a
C-MOVE.

## Work group 1: A requestor stores compressed pixel data with a declared transfer syntax

Blocked by: none

Delivers: A caller declares the transfer syntax of a data set. A JPEG 2000 or JPEG-LS data set then reaches the
in-repository server in a context with that exact syntax, with its fragments unchanged. When the peer accepted no
matching context, the store returns the error kind "no accepted presentation context", and no PDU leaves. A store with
no declared transfer syntax behaves as before, apart from that error kind.

Seams: the store operation of an association and its options, the association error type, and an in-repository
server whose supported contexts the test chooses. The tests build their contexts by hand, so this group does not need
work group 2.

Tasks:

1. Test: a characterisation test that stores a JPEG 2000 data set with the Storage preset on both sides, and records
   the error type and whether the server received any data. Then: no production change. The test documents the state
   before the work.
2. Test: table tests for the selection rule, one row per scenario of the three selection requirements. Then: the
   selection function, used by the requestor store.
3. Test: the new error kind, its two fields, and an error text with no value of the data set. Then: the error kind,
   returned for every result with no context. Update the existing tests that expect the kind "not established".
4. Test: one test per validation case (unrecognised syntax, encapsulated syntax with native pixel data, uncompressed
   syntax with encapsulated pixel data, encapsulated pixel data with no declared syntax). Then: the store option, the
   validation function, and the method that reports a recognised transfer syntax.
5. Test: loopback stores of the JPEG 2000 and JPEG-LS fixtures with a byte comparison of the encapsulated pixel data,
   a store to a peer that supports uncompressed syntaxes only, and a data set with no pixel data. Then: nothing more
   should be needed. A failure here is a defect in tasks 2 to 4.

Acceptance: `mise run test:dimse` and `mise run test:dicom` pass. A reviewer reads the loopback tests and sees the byte
comparison, the assertion that the server received no data on a refused store, and a successful store on the same
association afterwards. The spec scenarios of the first five requirements of `dimse-store` each map to a test.

## Work group 2: The library builds dedicated presentation contexts

Blocked by: none

Delivers: A caller passes (SOP Class, transfer syntax) pairs and a base list of contexts. The caller gets the base
list, unchanged, plus one dedicated presentation context per distinct compressed pair, or an error when the total
exceeds 128 contexts. The Storage preset and the default transfer syntax list keep their content and order.

Seams: the function that adds dedicated presentation contexts, and the existing preset functions.

Tasks:

1. Test: distinct pairs, duplicate pairs, an uncompressed pair, a pair for a SOP Class outside the base, odd and
   distinct identifiers, an unchanged base slice, and the error above 128 contexts. Then: the pair type and the
   function.
2. Test: the two existing tests that pin the preset and the default list pass unchanged. Then: no change.
3. Then: the reference page for DIMSE documents the option, the function, the selection rule and the error kind, with
   one runnable example that stores a compressed file. Remove the text that says the selection is deferred.

Acceptance: the tests of this group pass, the example compiles as a Go example test, and `mise run docs:build`
succeeds.

## Work group 3: A C-GET returns compressed instances unchanged

Blocked by: 1

Delivers: A C-GET handler supplies each instance as a file, with its transfer syntax. When the requestor proposed a
context with that syntax and holds the Storage SCP role, it receives the instance with its fragments unchanged. A
sub-operation with no matching context, or with an instance that fails validation, counts as failed. The retrieve
continues and the association stays open. A handler of the existing kind keeps working.

Seams: the optional file handler interface for C-GET, the C-GET operation of an association, and an in-repository
server.

Tasks:

1. Test: a requestor proposes a JPEG 2000 Storage context with the Storage SCP role, and a file handler supplies the
   JPEG 2000 fixture. Then: the interface, one sub-operation loop for both handler shapes, the selection function in
   the Get SCP, and the capability report for a server that has only the file handler.
2. Test: a requestor proposes uncompressed contexts only, and the handler supplies one compressed and one uncompressed
   instance. The test asserts one failed and one completed sub-operation and a Warning final status. Then: nothing
   more should be needed.
3. Test: the handler supplies an instance that fails validation and then a valid one. Then: the validation call in
   the Get SCP, before the selection.
4. Then: the reference page documents the interface, and the server configuration that lets a requestor get a
   compressed syntax when it proposes several syntaxes in one context.

Acceptance: `mise run test:dimse` passes, and every existing C-GET test passes unchanged. The scenarios of the two
retrieve requirements of `dimse-store` each map to a test over C-GET.

## Work group 4: A C-MOVE sends compressed instances and reopens the destination association for a new pair

Blocked by: 1, 2

Delivers: A C-MOVE handler supplies each instance as a file. The Move SCP opens the first destination association as
it does today. When an instance needs a (SOP Class, transfer syntax) pair that the current association did not
propose, the Move SCP releases that association and opens another that proposes the Storage preset and every
compressed pair seen so far. A retrieve of uncompressed instances opens one association, as before. Cancel and
release behave as before.

Seams: the optional file handler interface for C-MOVE, the C-MOVE operation of an association, and two in-repository
servers (the Move SCP and the destination). The type that owns the destination association has its own unit tests.

Tasks:

1. Test: unit tests for the owner type. No reopen for a known pair, one reopen for a new pair, the reopened
   association proposes every pair seen so far, a failed reopen leaves no association and the next instance tries
   again, and the end of the retrieve releases the current association. Then: the type, with the deferred release
   moved into it.
2. Test: a loopback move of the JPEG 2000 fixture with a byte comparison at the destination. Then: the interface, and
   both handler shapes routed into the one sub-operation loop.
3. Test: a later instance needs another pair, an uncompressed retrieve opens one association, the destination refuses
   the compressed syntax, and a handler supplies an instance that fails validation. Each test asserts the count of
   destination associations and the sub-operation counts. Then: nothing more should be needed.
4. Test: a C-CANCEL after the second destination association opened. The test asserts the Cancel status, the counts,
   and a release on both associations. Then: fix what the test finds.
5. Then: the reference page documents the interface and the reopen behaviour, with its bound of one association plus
   one per distinct pair.

Acceptance: `mise run test:dimse` passes with the race detector, and every existing test of the Move SCP passes
unchanged. The scenarios of the Move SCP requirement of `dimse-store` each map to a test.

## Work group 5: radx store sends compressed files unchanged

Blocked by: 1, 2

Delivers: An operator stores a batch with no `--transcode-to`. The command reads the header of every file first, then
each worker proposes the Storage preset plus one dedicated presentation context per compressed pair in the batch. A
compressed file arrives unchanged. A file that the peer refuses fails alone, with a message that names the transfer
syntax and `--transcode-to`, and the worker keeps its association. More than 92 distinct compressed pairs stops the
command with a usage error before any send. `--transcode-to` keeps its meaning.

Seams: the `store` command, run against an in-repository server, with its output and its exit code.

Tasks:

1. Test: one test per scenario of `cli-store`, each with its exit code. Then: no production change yet. The tests fail
   on the unchanged command.
2. Test: the mixed batch, the uncompressed batch and the limit of 92 pairs. Then: the header scan and the proposal
   list of each worker.
3. Test: the JPEG 2000 file to a peer that accepts JPEG 2000. Then: a compressed file passes through when
   `--transcode-to` is empty, and the worker declares the transfer syntax.
4. Test: the peer that accepts uncompressed syntaxes only, and the next file on the same association. Then: the worker
   keeps its association after the new error kind, and the message carries the hint.
5. Then: the help text and the reference page for the CLI state the new default.

Acceptance: the tests of this group pass, `radx store --help` matches the reference page, and `mise run docs:build`
succeeds.

## Work group 6: Conformance statement, changelog and whole-suite check

Blocked by: 1, 2, 3, 4, 5

Delivers: The conformance statement says that DIMSE sends the encapsulated syntaxes in a dedicated presentation
context. The changelog lists the additions and, under their own heading, the two breaking changes: the error kind,
and the default of `radx store`. Three follow-up issues exist in Linear.

Seams: none. This group changes documents and runs the checks.

Tasks:

1. Then: update the transfer syntax tiers of the conformance statement. The literal of the default transfer syntax
   list in that page stays unchanged.
2. Then: add the changelog entries under the unreleased heading.
3. Then: run `mise run cover` and `mise run lint`. Build with the JPEG 2000 codec tag where the codec library is
   installed, and state in the pull request whether that build ran.
4. Then: create the three follow-up issues and name COR-160 in each: `radx scp` accepting compressed syntaxes,
   `radx get` proposing them, and a wrapper that stores a file in one call.

Acceptance: both commands pass, `mise run docs:build` succeeds, and the pull request body lists the three issue keys.

## After the pull request

- Tick the tasks of the OpenSpec change before the pull request opens, and archive the change after it merges.
- Tell the owner of COR-162 that `radx get` does not yet propose compressed syntaxes. Its retrieve leg needs DICOMweb
  WADO-RS or the follow-up issue.
