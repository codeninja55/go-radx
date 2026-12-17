# Proposal

## Why

A study with compressed pixel data cannot go to a PACS over C-STORE. The DIMSE store proposes only the four
uncompressed and deflated transfer syntaxes, and it selects the presentation context by SOP Class only. `radx store`
refuses a compressed file unless the operator passes `--transcode-to`, which decompresses it. The DICOMweb STOW-RS
client already sends a compressed file unchanged, so this gap is in the DIMSE path only. Linear issue COR-160 tracks
it, and COR-162 (compressed legs in the DIMSE interop tests) waits for it.

## What Changes

- A caller of the DIMSE store can state the declared transfer syntax of the data set it sends. The store then selects
  the presentation context by SOP Class and transfer syntax.
- The library can build a dedicated presentation context for each (SOP Class, compressed transfer syntax) pair, so
  that an accepted context guarantees that syntax.
- A send of lossy pixel data fails with a typed error when the peer accepted no matching presentation context. A send
  of lossless pixel data then goes decompressed in an uncompressed context (PS3.5 10.1). See
  `docs/adr/0001-no-silent-transcode-on-dimse-send.md` and `docs/adr/0002-decompress-lossless-on-dimse-send.md`.
- **BREAKING** The error for "no accepted presentation context" gets its own kind. A send with no accepted context for
  the SOP Class returns that kind in place of the kind "not established".
- A C-GET or C-MOVE handler can supply each instance together with its transfer syntax. The sub-operation C-STORE then
  applies the same selection rule.
- The Move SCP opens another destination association when an instance needs a (SOP Class, transfer syntax) pair that
  the current association did not propose.
- **BREAKING** `radx store` sends a compressed file unchanged by default. Before this change it failed that file and
  named `--transcode-to`. The flag keeps its meaning: an explicit request to decompress before the send.

Not changed:

- `StorageContexts()` and `DefaultTransferSyntaxes` keep their content and order.
- A send with no declared transfer syntax and native or no pixel data goes in an accepted uncompressed presentation
  context, as it does in `v0.14.0`. Two cases change: such a send never selects an encapsulated presentation context,
  and a data set with encapsulated pixel data returns a validation error before any I/O.
- The existing `GetHandler` and `MoveHandler` interfaces keep their signatures.

Out of scope, each as a follow-up issue:

- `radx scp` accepting compressed transfer syntaxes on an inbound C-STORE.
- `radx get` proposing compressed transfer syntaxes as the requestor.
- A convenience wrapper that stores a `*dicom.File` in one call.
- Tests against a third-party PACS. COR-162 covers them.

## Capabilities

### New Capabilities

- `dimse-store`: sending a data set over C-STORE, as a requestor and as a C-GET or C-MOVE sub-operation. This change
  adds the requirements for the declared transfer syntax, the dedicated presentation context, the selection rule and
  the typed error.
- `cli-store`: the `radx store` command. This change adds the requirements for sending compressed files unchanged.

### Modified Capabilities

None. The repository has no main specs yet.

## Impact

- `dimse` package: one new store option, one new function that builds dedicated presentation contexts, one new
  association error kind with two new fields on `AssociationError`, and two new optional handler interfaces. The Move
  SCP and the Get SCP change how they select a context for a sub-operation.
- `cmd/radx`: `radx store` reads the File Meta Information of every input file before it opens an association.
- Callers that test for the kind `AssociationNotEstablished` after a store with no accepted context must test for the
  new kind.
- Documentation: `CHANGELOG.md`, `docs/reference/dimse.md`, `docs/reference/cli.md`, `docs/conformance/dicom.md`, and
  `UBIQUITOUS_LANGUAGE.md` (two terms, already added).
- Not verified by this change: acceptance of a compressed transfer syntax by any third-party PACS. Every test uses
  the in-repository DIMSE server.
