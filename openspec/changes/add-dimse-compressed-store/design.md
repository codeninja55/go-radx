# Design

## Context

See `proposal.md` for the motivation and `docs/adr/0001-no-silent-transcode-on-dimse-send.md` for the decision not to
transcode. The state of the code at `v0.14.0`:

- `dimse/store.go` holds `Association.Store(ctx, *dicom.DataSet, ...StoreOption)`. Its `contextForStorage` returns the
  first accepted context whose abstract syntax is the SOP Class. A `dicom.DataSet` holds no transfer syntax, and the
  encapsulated pixel value (`dicom/encapsulated.go`) records the fragment stream only, not its syntax.
- An accepted presentation context holds one transfer syntax. The acceptor in `dimse/acse/negotiate.go` picks its own
  first supported syntax that the requestor also proposed.
- `dimse/presentation.go` holds `DefaultTransferSyntaxes` (four uncompressed and deflated syntaxes). A test and
  `docs/conformance/dicom.md` pin its content and order. `dimse/presets.go` holds `StorageContexts()` with 36 SOP
  Classes. The library knows 12 encapsulated syntaxes, and one association allows 128 contexts (odd identifiers 1 to
  255).
- `dimse/get_scp.go` holds `getSubOperationStore.contextForStorage`, which selects by SOP Class among the contexts
  that the requestor proposed and for which it was granted the Storage SCP role.
- `dimse/move_scp.go` holds `serveMoveMessage`. It opens the destination association with `StorageContexts()` before
  the handler yields a match, and it answers `0xA702` when that association fails.
- `dimse/handler.go` holds `GetHandler` and `MoveHandler`. Each yields `(Status, *dicom.DataSet)`. The dispatcher
  finds a handler capability with a type assertion.
- `cmd/radx/internal/command/store.go`: each worker reads one file, calls `prepareForStore` (which fails a compressed
  file with no `--transcode-to`), opens its association with `StorageContexts()` on the first sendable file, and keeps
  it for its queue. A `Store` error makes the worker release the association.
- `dicom/dataset_codec.go` returns a `*dicom.ValueError` ("transcode it first") when it writes encapsulated pixel data
  under an uncompressed syntax. COR-160 states, from reading only, that a compressed data set fails this way today
  before any PDU leaves. No test proves it yet.

Constraints: the repository rules "tolerance is not guessing", "existing fail-closed behaviour stays", and "no error or
log holds PHI". The minimum Go version is 1.26.4.

## Goals / Non-Goals

**Goals:**

- One selection rule, in one place, that the requestor store, the Get SCP and the Move SCP all use.
- For a caller that states no declared transfer syntax, a send in an accepted uncompressed presentation context
  behaves as before. Three things change: the error kind, such a send never selects an encapsulated presentation
  context, and encapsulated pixel data returns a validation error before any I/O.
- A proposal list that guarantees a compressed syntax when the peer accepts it.

**Non-Goals:**

- A transfer syntax field on `dicom.DataSet`.
- A change to `DefaultTransferSyntaxes`, to `StorageContexts()`, or to the signatures of `GetHandler` and
  `MoveHandler`.
- A fallback that decompresses lossy pixel data, or that compresses pixel data, inside the library.
- A preference order between compressed syntaxes. The library sends what the caller declared.

## Decisions

### 1. The declared transfer syntax is a store option

Signature: `func WithStoreTransferSyntax(ts dicom.TransferSyntax) StoreOption` in `dimse/store.go`. The name follows
`WithStoreMessageID`. With no option, the declared transfer syntax is absent.

One unexported validation function sits beside the selection function of decision 2. Every sender calls it before
the selection: the requestor `Store`, the Get SCP and, through `Store`, the Move SCP. It returns `*ValidationError`
in three cases, before any I/O:

- The declared syntax is not recognised. "Recognised" means the four uncompressed syntaxes and the 12 encapsulated
  syntaxes that `dicom` reads and writes. `dicom.TransferSyntax.IsEncapsulated` returns true for any unknown UID, so
  the function cannot use it alone. The `dicom` package gets one exported method that reports this, built on the
  existing unexported `supportedEncapsulated`.
- The declared syntax is encapsulated and the pixel data is native. The two could be read in two ways, so the
  repository rule keeps this case hard.
- The declared syntax is uncompressed or absent and the pixel data is encapsulated. The error text tells the caller
  to declare the transfer syntax.

The third case changes an error type. Today the encoder returns `*dicom.ValueError` ("transcode it first") for it,
while `fragmentMessage` builds the whole message, so no PDU leaves. A scratch run of `dicom.EncodeDataSet` on both
fixtures confirmed the error type. Task 1.1 pins the behaviour over DIMSE before any production change. The send
stays fail-closed. Only the type and the text change, and `exitcode.Classify` may then choose another exit class for
`radx store`. Task 5.1 asserts the exit code.

Alternatives considered: a `StoreFile(ctx, *dicom.File)` entry point, rejected because a forwarder that received a
data set from `StoreHandler` has `OpInfo.TransferSyntax` and no `File`. A syntax field on `DataSet`, rejected because
it changes the core data model for one caller and goes stale when the caller changes the pixel data.

### 2. One selection function

An unexported function in `dimse` takes the SOP Class, the declared transfer syntax, whether the data set holds pixel
data, and the candidate contexts as `(id, abstract syntax, transfer syntax)` values in proposal order. It returns the
context to use, or the transfer syntax that it needed and did not find. The rule:

1. Declared syntax encapsulated and pixel data present: the first candidate with the SOP Class and exactly that
   syntax.
2. Declared syntax uncompressed or absent: the first candidate with the SOP Class and an uncompressed syntax.
3. Declared syntax encapsulated and no pixel data: rule 2. An encapsulated transfer syntax applies only when Pixel
   Data is present in the top level data set (PS3.5 A.4).

"Pixel data present" means the data set holds `(7FE0,0010)`. Float and Double Float Pixel Data are native by
definition, so they do not count.

`Association.contextForStorage` and `getSubOperationStore.contextForStorage` each build their candidate list as they
do now and call this function. The Get SCP keeps its role check before the call.

Alternative considered: two copies of the rule, one per call site. Rejected. The two sites already drift in small
ways, and the rule must be identical for a requestor and a sub-operation.

### 3. A new association error kind

`AssociationNoAcceptedContext` joins `AssociationErrorKind`, with the name "no accepted presentation context".
`AssociationError` gets two fields, `SOPClassUID dicom.SOPClassUID` and `TransferSyntax dicom.TransferSyntax`, which
are empty for the other kinds. `TransferSyntax` holds the declared syntax when the rule needed an exact match, and is
empty when any uncompressed syntax was acceptable. Both are protocol identifiers, not patient values. `SOPClassUID`
stays empty when the value of `(0008,0016)` is not a valid UID, so that no other text reaches the error.

`Store` returns this kind for every "no context" result, which includes the existing case of no context for the SOP
Class. That case returned `AssociationNotEstablished` before, so this is a breaking change for a caller that tests the
kind. The module is at `v0.14.0`, and the old kind was untrue for an established association.

Alternative considered: a new error type. Rejected. `exitcode.Classify` already maps `*AssociationError` to the
network exit class, and a caller that uses `errors.As` for it keeps working.

### 4. A function that adds dedicated presentation contexts

```go
type StorageSyntax struct {
    SOPClass       dicom.SOPClassUID
    TransferSyntax dicom.TransferSyntax
}

func AddDedicatedContexts(base []PresentationContext, pairs ...StorageSyntax) ([]PresentationContext, error)
```

in `dimse/presets.go`. It copies `base`, drops duplicate pairs and pairs with an uncompressed syntax, and appends one
context per remaining pair with the next free odd identifier. It returns a `*ValidationError` when the result exceeds
128 contexts, and when a pair has an empty transfer syntax or one that the library does not recognise: the library
treats any unknown UID as encapsulated, and a silent skip would hide the mistake until the store fails. It adds a
context for a pair even when `base` has no context for that SOP Class. In that case it first adds one context for the
SOP Class with `DefaultTransferSyntaxes`, because a requestor offers Implicit VR Little Endian in at least one
presentation context of each abstract syntax that it proposes (PS3.5 10.1). It does not change a SOP Class that `base`
covers.

Alternatives considered: a larger preset, rejected because 36 SOP Classes times 12 syntaxes is 432 contexts. Adding
the compressed syntaxes to each existing context, rejected because the acceptor then picks one syntax and the sender
has no guarantee.

### 5. Optional handler interfaces that yield a file

```go
type GetFileHandler interface {
    GetFile(ctx context.Context, query *dicom.DataSet, level QueryLevel, info OpInfo) iter.Seq2[Status, *dicom.File]
}

type MoveFileHandler interface {
    MoveFile(
        ctx context.Context, query *dicom.DataSet, level QueryLevel, dest AETitle, info OpInfo,
    ) iter.Seq2[Status, *dicom.File]
}
```

The method names differ from `Get` and `Move` so that one type can implement both the old and the new interface. The
dispatcher prefers the file interface when a handler has both. The runtime reads `File.Meta.TransferSyntaxUID` as the
declared transfer syntax and sends `File.DataSet`. A file with a nil `Meta` or an empty syntax has no declared
transfer syntax. A server that has only a file handler advertises the same capability as one with the old handler.

Internally the two shapes meet in one sub-operation loop that receives `(Status, data set, declared syntax)`. The old
handler feeds it with an absent syntax.

Alternative considered: a new struct type for "data set plus syntax". Rejected. `dicom.File` already is that pair, and
an archive reads its instances with `dicom.ReadFile`.

### 6. The Move SCP reopens the destination association for a new pair

The Move SCP opens the destination association for the first matched instance, as the brainstorm agreed. An earlier
version of this design opened it with `StorageContexts()` before the first match and answered `0xA702` on a failure.
PS3.4 C.4.2.3.1 counts a sub-operation that the SCP cannot initiate as a failed sub-operation, so a destination that
does not open now counts every instance as failed. The SCP dials such a destination at most twice: once with the pair
of the first instance, and once with the Storage preset alone, because the first refusal can concern the pair. A
retrieve of uncompressed instances still opens one association with the same proposals as before.

A permanent A-ASSOCIATE-RJ is an answer to one proposal, not a sign that the destination is away. The SCP records
it for the pair, or for the known pairs alone, and does not send that proposal again in the retrieve. A pair that
the destination has not seen still gets its own proposal, so a destination that rejects the preset alone can still
receive a compressed instance. Dials follow the count of distinct pairs. A failed dial, a timeout and a transient
rejection keep the bound of two dials before the first association opens.

A small unexported type owns the destination association for one retrieve. It holds the current association and the
set of compressed pairs that it proposed. For each instance:

1. When the instance needs an exact match (rule 1) and its pair is not in the set, release the current association,
   add the pair to the set, and open another association with `AddDedicatedContexts(StorageContexts(), set...)`.
2. Call `Store` with `WithStoreTransferSyntax`. A "no accepted presentation context" error counts as a failed
   sub-operation, through the existing error branch.

When the new association fails to open, the instance counts as failed and the type holds no association. The pair does
not join the set, so the next instance tries to open an association with the previous set, which the destination
accepted. A later instance with the same pair tries the larger proposal again. When the pair set would exceed 128
contexts, the instance counts as failed and the current association stays.

The existing deferred release moves into this type, so that it releases whichever association is current when the
retrieve ends. The cancel watcher reads the inbound association only, so it does not change. A reopen runs between
two sub-operations, never during one, and it uses the handler context so that a C-CANCEL stops it. When the
destination does not answer a release, the type closes the transport, because one retrieve can now hold several
associations in turn.

Alternatives considered: read all matches first and then associate once, rejected because it holds a study in memory.
A server option that lists the archive's syntaxes, rejected because it does not propose the syntax of the data set and
36 SOP Classes times three syntaxes already needs 108 contexts.

### 10. Retrieve responses follow PS3.4 C.4.2 and C.4.3

Four behaviours of the Get SCP and the Move SCP predate this change and deviated from the standard. This change makes
failed sub-operations more common, so it corrects them:

- A final response with a Failure, Warning or Cancel status carries the Failed SOP Instance UID List (0008,0058) when
  at least one sub-operation failed. The list holds at most 65,534 bytes, the limit of one UI value in an explicit VR
  transfer syntax.
- A Pending response carries Number of Remaining Sub-operations when the handler implements the optional interface
  `RetrieveCounter`. The handlers stream their matches, so the runtime cannot count them. Reading all matches first
  was rejected in decision 6 because it holds a study in memory.
- A retrieve whose sub-operations all failed answers `0xC000`. Tables C.4-2 and C.4-3 list "Sub-operations Complete -
  All yielding Failure" in the Cxxx range, and `0xA702` is "Refused: Out of resources".
- The final status comes from counts wider than the 16-bit counts of a response. A failed count that wrapped to zero
  made a retrieve of 65,536 failed sub-operations answer Success. A response carries 65,535 for a larger count.
- The destination association opens for the first instance (decision 6).

### 7. The Get SCP only selects

In a C-GET the requestor proposed the contexts, so the Get SCP cannot add one. It applies the selection function to
the accepted, role-granted contexts. No match returns `StatusStoreCannotUnderstand` for that sub-operation, as the
existing code does for a missing SOP Class context, and the retrieve continues.

`getSubOperationStore.send` writes the message itself and does not call `Store`. It therefore calls the validation
function of decision 1 before the selection. A validation error also returns `StatusStoreCannotUnderstand` for that
sub-operation. Without this call, an instance with a wrong syntax would reach the encoder, and `send` would report
the encoder error as a wire fault that ends the retrieve.

A server operator who wants to return compressed instances over C-GET must list the compressed syntaxes in the
supported contexts given to `NewServer`. The acceptor prefers its own order, so the operator places a compressed
syntax first when a requestor proposes it together with uncompressed syntaxes in one context. `docs/reference/dimse.md`
states this.

### 8. radx store scans the File Meta Information first

Before `transferAll` starts the workers, the command reads each input file with `dicom.ReadFile` and
`dicom.WithStopAtPixelData()`, and collects the pair (SOP Class UID, Transfer Syntax UID) of every file whose syntax
is encapsulated. The SOP Class UID comes from `(0008,0016)` of the data set, the element that `Store` selects on, and
not from the Media Storage SOP Class UID of the File Meta Information, so a file in which the two differ still gets
the context that its send needs. A file that fails to read adds no pair, and the worker reports it later as it does
now. The scan cannot see whether a file holds pixel data, so a compressed-syntax file with none also adds a pair.
With `--transcode-to`, the scan is skipped and no pair is collected, because every file goes uncompressed.

`StoreCmd.associate` proposes `AddDedicatedContexts(StorageContexts(), pairs...)`. An error from that function is a
usage error before any association opens. Each worker passes `WithStoreTransferSyntax(f.Meta.TransferSyntaxUID)`.
`prepareForStore` no longer fails a compressed file when `--transcode-to` is empty.

A "no accepted presentation context" error leaves the association intact, so the worker records the per-file failure
and keeps the association. The message adds the hint to use `--transcode-to`. That failure now covers lossy files
and files that the library cannot decompress. Decision 9 covers lossless files.

Alternative considered: no scan, and a new association whenever a worker meets a new pair. Rejected. It costs
associations on the PACS, and the number of associations then depends on file order.

### 9. Lossless pixel data is decompressed when the peer refuses its transfer syntax

PS3.5 10.1 requires a sender to convert a data set to the Default Transfer Syntax, unless the pixel data is lossy or
is too long. ADR 0002 records the decision to conform. One unexported function, `prepareStorage`, wraps the selection
function of decision 2. The requestor `Store` and the Get SCP call it, and the Move SCP reaches it through `Store`.

When the selection finds no context, the declared syntax is encapsulated and lossless, and the data set holds pixel
data, the function selects the first uncompressed context of the SOP Class. It decodes the frames before any PDU
leaves and sends a copy of the data set. The copy shares every element value with the source except Pixel Data and
the Image Pixel attributes that `dicom.File.SetPixelData` reconciles.

The function returns the "no accepted presentation context" error, with the cause in `Err`, when the build has no
decoder, when the decompressed length exceeds a 32-bit length, or when the decoded frames do not fill the Image Pixel
attributes. It checks the count of frames and the length of each frame, because frames of unequal length can add to
the expected total. It selects a little-endian context only, because the decoders give little-endian samples. The last
check exists because a 1-bit image stored as one RLE byte for each pixel decodes to eight times the described length.

The decompression is one pass in `dicom.DecompressPixelData`. It decodes each frame once, compares it with the
Image Pixel attributes, and checks the context before each frame. Before it decodes, it compares the described native
length with a limit of the AE (`WithMaxDecompressedPixelData`, 256 MiB for one instance by default), because a
small compressed instance can describe a large frame. `dicom.Transcode` stays tolerant of a frame length that
differs from the attributes, for a conversion that a user requests.

`WithStoreSentTransferSyntax` reports the syntax in use, and `radx store` writes it in each per-file result.

## Risks / Trade-offs

- [The reopen logic damages cancel or release behaviour in the Move SCP] → The association owner is one small type
  with its own unit tests. The existing cancel tests of the Move SCP must pass unchanged, and a new test cancels after
  a reopen.
- [A PACS limits the association rate, and a retrieve with many pairs reopens often] → Each reopen proposes every pair
  seen so far, so the count of associations is at most one plus the count of distinct pairs. The reference documents
  state this.
- [The error kind change breaks a caller] → `CHANGELOG.md` lists it under a breaking heading, and the `Store` doc
  comment names the new kind.
- [The scan doubles the file opens of `radx store`] → `WithStopAtPixelData` stops before the large element. The cost
  is one header read per file.
- [The ticket's claim about today's failure is wrong] → Task 1.1 is a characterisation test that runs before any
  production change. Decision 1 states what changes if a PDU leaves.
- [A requestor proposes one context with a compressed and an uncompressed syntax, and our acceptor picks the
  uncompressed one] → The C-GET sub-operation then decompresses a lossless instance and fails for a lossy one. This is
  correct under the two ADRs, and
  decision 7 documents the server configuration that avoids it.
- [A compressed file with a SOP Class outside the preset now stores, while the same file uncompressed does not] →
  Accepted. The preset is unchanged by this change, and the reference documents state the difference.

## Open Questions

- The exported name of the `dicom` method that reports a recognised transfer syntax. It does not change the specs or
  the tasks.
