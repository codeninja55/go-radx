---
status: superseded in part by ADR 0002
---

# A DIMSE send never transcodes silently

[ADR 0002](0002-decompress-lossless-on-dimse-send.md) supersedes this decision for lossless pixel data. This
decision still holds for lossy pixel data.

A DataSet has no transfer syntax of its own, and one accepted presentation context carries exactly one transfer
syntax. When the library sends compressed pixel data over C-STORE, including a C-GET or C-MOVE sub-operation, the
caller states the declared transfer syntax and the library requires an accepted presentation context with that exact
syntax. When the peer accepted none, the send fails with a typed error before any PDU leaves, because a change of
compression alters clinical pixel data and the caller must decide that, not the library.

## Considered options

- **Decompress on send when the peer refuses the compressed syntax.** Rejected. It hides a lossy-to-native or
  lossless-to-native change from the caller, it needs a pixel codec that is optional in this library, and the stored
  object no longer matches the source.
- **Infer the syntax from the pixel data.** Rejected. Encapsulated pixel data shows that it is compressed, not in
  which syntax, so an inferred value is a guess.
- **Propose every compressed syntax for every Storage SOP Class.** Rejected. 12 encapsulated syntaxes for 36 SOP
  Classes need 432 presentation contexts, and one association allows 128.

## Consequences

- A caller that wants a fallback catches the typed error and transcodes explicitly, for example with
  `radx store --transcode-to`.
- A DataSet with no pixel data converts between syntaxes without loss, so it may travel in an uncompressed context.
- The sender must know the (SOP Class, transfer syntax) pairs before it opens the association, or open another
  association when a new pair appears.
