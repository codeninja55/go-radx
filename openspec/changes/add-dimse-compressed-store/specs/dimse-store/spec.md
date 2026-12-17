# Spec Delta

## Purpose

Lets a caller send a DICOM data set to a peer over C-STORE, as a requestor and as a C-GET or C-MOVE sub-operation,
without a change to compressed pixel data that the caller did not request.

## ADDED Requirements

### Requirement: A caller can state the declared transfer syntax of a data set

The library SHALL let the caller of a C-STORE state the transfer syntax of the data set it sends. This value is the
declared transfer syntax. The library SHALL NOT infer a transfer syntax from the content of the data set.

#### Scenario: No declared transfer syntax keeps the existing behaviour

- **WHEN** the caller sends a data set with native pixel data and states no declared transfer syntax
- **THEN** the library selects an accepted presentation context for the SOP Class with an uncompressed transfer syntax
- **AND** the library encodes the data set in the transfer syntax of that context

#### Scenario: Declared transfer syntax that the library does not recognise

- **WHEN** the caller states a declared transfer syntax that is not a transfer syntax the library reads and writes
- **THEN** the send returns a validation error
- **AND** the library sends no PDU for that C-STORE

#### Scenario: Encapsulated declared transfer syntax with native pixel data

- **WHEN** the caller states an encapsulated declared transfer syntax for a data set that holds native pixel data
- **THEN** the send returns a validation error
- **AND** the library sends no PDU for that C-STORE

#### Scenario: Uncompressed declared transfer syntax with encapsulated pixel data

- **WHEN** the caller states an uncompressed declared transfer syntax for a data set that holds encapsulated pixel data
- **THEN** the send returns a validation error
- **AND** the library sends no PDU for that C-STORE

#### Scenario: Encapsulated pixel data with no declared transfer syntax

- **WHEN** the caller sends a data set that holds encapsulated pixel data and states no declared transfer syntax
- **THEN** the send returns a validation error whose text tells the caller to declare the transfer syntax
- **AND** the library sends no PDU for that C-STORE
- **AND** the association stays usable for the next operation

### Requirement: Compressed pixel data needs a presentation context with the exact transfer syntax

When the declared transfer syntax is encapsulated and the data set holds pixel data, the library SHALL send the data
set only in an accepted presentation context that has the SOP Class of the data set and exactly the declared transfer
syntax.

#### Scenario: JPEG 2000 data set goes with its fragments unchanged

- **WHEN** the peer accepted a presentation context for the SOP Class with JPEG 2000 Lossless, and the caller sends a
  data set read from a JPEG 2000 Lossless file with that declared transfer syntax
- **THEN** the peer receives the C-STORE in that presentation context
- **AND** the encapsulated pixel data that the peer receives is byte-identical to the encapsulated pixel data of the
  file

#### Scenario: JPEG-LS data set goes with its fragments unchanged

- **WHEN** the peer accepted a presentation context for the SOP Class with JPEG-LS Lossless, and the caller sends a
  data set read from a JPEG-LS Lossless file with that declared transfer syntax
- **THEN** the encapsulated pixel data that the peer receives is byte-identical to the encapsulated pixel data of the
  file

#### Scenario: Peer accepted a different compressed transfer syntax only

- **WHEN** the declared transfer syntax is JPEG 2000 Lossless, and the only accepted presentation contexts for the SOP
  Class have JPEG-LS Lossless and Explicit VR Little Endian
- **THEN** the send fails with the error for no accepted presentation context

### Requirement: An uncompressed data set never goes in an encapsulated presentation context

When the declared transfer syntax is uncompressed or absent, the library SHALL select only an accepted presentation
context with an uncompressed transfer syntax. The library MAY encode the data set in a different uncompressed transfer
syntax than the declared one.

#### Scenario: Only an encapsulated context was accepted

- **WHEN** the caller sends a data set with native pixel data and no declared transfer syntax, and the only accepted
  presentation context for the SOP Class has JPEG 2000 Lossless
- **THEN** the send fails with the error for no accepted presentation context

#### Scenario: Declared Explicit VR Little Endian, accepted Implicit VR Little Endian

- **WHEN** the declared transfer syntax is Explicit VR Little Endian and the only accepted presentation context for the
  SOP Class has Implicit VR Little Endian
- **THEN** the library sends the data set in that presentation context, encoded as Implicit VR Little Endian

### Requirement: A data set without pixel data goes in an uncompressed presentation context

When the declared transfer syntax is encapsulated and the data set holds no pixel data, the library SHALL use an
accepted presentation context with an uncompressed transfer syntax. The library SHALL NOT use a presentation context
with an encapsulated transfer syntax, because an encapsulated transfer syntax applies only when Pixel Data is present
in the top level data set (PS3.5 A.4).

#### Scenario: Uncompressed context is used when an exact context also exists

- **WHEN** a data set with no pixel data has the declared transfer syntax JPEG 2000 Lossless, and the peer accepted one
  context with JPEG 2000 Lossless and one with Explicit VR Little Endian for the SOP Class
- **THEN** the library sends the data set in the Explicit VR Little Endian context

#### Scenario: Only an exact context was accepted

- **WHEN** a data set with no pixel data has the declared transfer syntax JPEG 2000 Lossless, and the only accepted
  context for the SOP Class has JPEG 2000 Lossless
- **THEN** the send returns the error for no accepted presentation context
- **AND** no PDU leaves

#### Scenario: Uncompressed context is used when no exact context exists

- **WHEN** a data set with no pixel data has the declared transfer syntax JPEG 2000 Lossless, and the only accepted
  context for the SOP Class has Explicit VR Little Endian
- **THEN** the library sends the data set in that context, encoded as Explicit VR Little Endian
- **AND** the send returns no error

### Requirement: Lossless pixel data is decompressed when the peer accepted no exact context

When the declared transfer syntax is encapsulated and lossless, the data set holds pixel data, and the peer accepted
no presentation context with that syntax, the send SHALL decompress a copy of the data set and SHALL send it in the
first accepted uncompressed presentation context of the SOP Class (PS3.5 10.1). The send SHALL NOT change the
caller's data set. The caller SHALL be able to learn the transfer syntax in use.

#### Scenario: Peer accepted only an uncompressed context for RLE Lossless pixel data

- **WHEN** the declared transfer syntax is RLE Lossless, the data set holds pixel data, and the peer accepted only an
  Explicit VR Little Endian context for the SOP Class
- **THEN** the peer receives the data set in that context with native pixel data
- **AND** the pixel values equal the decoded pixel values of the source
- **AND** the caller's data set still holds the encapsulated pixel data
- **AND** the option for the sent transfer syntax reports Explicit VR Little Endian

#### Scenario: The pixel data cannot be decompressed

- **WHEN** the build has no decoder for the declared lossless transfer syntax, the decoded frames do not match the
  Image Pixel attributes, or a sequence item of the data set holds encapsulated Pixel Data
- **THEN** the send returns an association error of the kind "no accepted presentation context" that holds the cause
- **AND** no PDU leaves

#### Scenario: The decompressed pixel data is over the limit

- **WHEN** the Image Pixel attributes describe more native pixel data than the limit of the sending AE
- **THEN** the send returns an association error of the kind "no accepted presentation context" that holds the
  limit error
- **AND** no frame is decoded and no PDU leaves

#### Scenario: The context ends during the decompression

- **WHEN** the context of the send ends after a frame is decoded
- **THEN** no further frame is decoded and the send returns the context error
- **AND** no PDU leaves

#### Scenario: Peer accepted only an Explicit VR Big Endian context

- **WHEN** the declared transfer syntax is lossless and the peer accepted only an Explicit VR Big Endian context for
  the SOP Class
- **THEN** the send returns an association error of the kind "no accepted presentation context" without a cause,
  because it does not try to decompress
- **AND** no PDU leaves

### Requirement: No accepted presentation context is a typed error and nothing is sent

When no accepted presentation context satisfies the selection rule, the send SHALL return an association error of the
kind "no accepted presentation context". The error SHALL name the SOP Class and the transfer syntax that the send
needed. The library SHALL send no PDU for that C-STORE, and it SHALL NOT decompress lossy pixel data.

#### Scenario: Peer accepted only uncompressed contexts for lossy pixel data

- **WHEN** the declared transfer syntax is JPEG Extended, the data set holds pixel data, and the peer accepted only
  uncompressed presentation contexts for the SOP Class
- **THEN** the send returns an association error of the kind "no accepted presentation context"
- **AND** the error names the SOP Class and JPEG Extended
- **AND** the peer receives no PDU for that C-STORE
- **AND** the association stays usable for the next operation

#### Scenario: No accepted context for the SOP Class

- **WHEN** the peer accepted no presentation context for the SOP Class of the data set
- **THEN** the send returns an association error of the kind "no accepted presentation context", not of the kind "not
  established"

#### Scenario: The error holds no patient value

- **WHEN** a send fails with the error for no accepted presentation context
- **THEN** the error text holds the SOP Class UID and the transfer syntax, and no value from the data set other than
  those

### Requirement: The library builds dedicated presentation contexts

The library SHALL build, from a list of (SOP Class, transfer syntax) pairs, one dedicated presentation context for
each distinct pair whose transfer syntax is encapsulated. A dedicated presentation context proposes exactly one
transfer syntax. The built contexts SHALL extend a list of contexts that the caller supplies, with context identifiers
that do not collide.

#### Scenario: One context per distinct compressed pair

- **WHEN** the caller supplies the Storage preset and the pairs (CT Image Storage, JPEG 2000 Lossless) twice and (MR
  Image Storage, JPEG-LS Lossless) once
- **THEN** the result holds every context of the preset, unchanged, and two more contexts
- **AND** each of the two proposes exactly one transfer syntax
- **AND** every context identifier is odd and distinct

#### Scenario: Uncompressed pair adds no context

- **WHEN** the caller supplies the pair (CT Image Storage, Explicit VR Little Endian)
- **THEN** the result holds no context beyond those the caller supplied

#### Scenario: More contexts than one association allows

- **WHEN** the supplied contexts and the distinct compressed pairs together exceed 128 presentation contexts
- **THEN** the library returns an error and no context list

#### Scenario: The Storage preset is unchanged

- **WHEN** a caller requests the Storage preset after this change
- **THEN** the preset holds the same SOP Classes and the same four transfer syntaxes, in the same order, as before

### Requirement: Each SOP Class of a dedicated presentation context offers Implicit VR Little Endian

When the library builds a dedicated presentation context for a SOP Class that the supplied list does not cover, the
library SHALL also add one context for that SOP Class that offers Implicit VR Little Endian (PS3.5 10.1). The library
SHALL NOT change the contexts of a SOP Class that the supplied list covers.

#### Scenario: SOP Class outside the supplied contexts

- **WHEN** the caller supplies the Storage preset and the pairs (VL Photographic Image Storage, JPEG 2000 Lossless)
  and (VL Photographic Image Storage, JPEG-LS Lossless), and the preset has no context for that SOP Class
- **THEN** the result holds one more context for that SOP Class that offers Implicit VR Little Endian
- **AND** the result holds one dedicated presentation context for each of the two pairs

### Requirement: A retrieve handler can supply the transfer syntax of each instance

The library SHALL let a C-GET handler and a C-MOVE handler supply each matched instance together with its transfer
syntax. The library SHALL use that transfer syntax as the declared transfer syntax of the sub-operation C-STORE. A
handler that supplies a data set only SHALL keep working, and its instances have no declared transfer syntax.

#### Scenario: C-GET returns compressed pixel data unchanged

- **WHEN** a requestor proposed a Storage presentation context with JPEG 2000 Lossless, was granted the Storage SCP
  role, and the handler supplies a JPEG 2000 Lossless instance with its transfer syntax
- **THEN** the requestor receives the sub-operation C-STORE in that context
- **AND** the encapsulated pixel data is byte-identical to the encapsulated pixel data that the handler supplied

#### Scenario: Handler that supplies a data set only

- **WHEN** a handler of the existing kind supplies a data set with native pixel data
- **THEN** the sub-operation C-STORE goes in an uncompressed presentation context, as before this change

### Requirement: A sub-operation with no matching presentation context fails and the retrieve continues

When a C-GET or C-MOVE sub-operation has no accepted presentation context that satisfies the selection rule, the
library SHALL count that sub-operation as failed and SHALL continue with the next matched instance. The selection
rule includes the decompression of lossless pixel data. The library SHALL NOT decompress lossy pixel data.

#### Scenario: C-GET requestor proposed uncompressed contexts only

- **WHEN** a requestor proposed only uncompressed Storage contexts, and the handler supplies one instance that the
  library cannot decompress and then one uncompressed instance
- **THEN** the requestor receives no C-STORE for the first instance
- **AND** the requestor receives the second instance
- **AND** the final C-GET response reports one failed and one completed sub-operation, with a Warning status

#### Scenario: Handler supplies an instance that fails validation

- **WHEN** a C-GET or C-MOVE handler supplies an instance whose transfer syntax the library does not recognise, or
  whose transfer syntax disagrees with its pixel data, and then a valid instance
- **THEN** the library counts the first sub-operation as failed and sends no C-STORE for it
- **AND** the peer receives the second instance
- **AND** the association of the retrieve stays open

### Requirement: The Move SCP proposes the transfer syntax of the instances it sends

The Move SCP SHALL send each instance that has an encapsulated declared transfer syntax and pixel data in a dedicated
presentation context for its SOP Class and that transfer syntax. When the current destination association did not
propose that pair, the Move SCP SHALL release that association and open another that proposes the Storage preset and
every compressed pair seen so far in the retrieve.

#### Scenario: First compressed instance of a retrieve

- **WHEN** a C-MOVE matches one JPEG 2000 Lossless instance, the handler supplies it with its transfer syntax, and the
  destination accepts JPEG 2000 Lossless
- **THEN** the destination receives the instance in a context with JPEG 2000 Lossless
- **AND** the encapsulated pixel data is byte-identical to the encapsulated pixel data that the handler supplied

#### Scenario: A later instance needs another pair

- **WHEN** a C-MOVE matches a JPEG 2000 Lossless instance and then a JPEG-LS Lossless instance of the same SOP Class
- **THEN** the destination receives both instances, each in a context with its own transfer syntax
- **AND** the association that carries the second instance also proposed the pair of the first instance

#### Scenario: Destination does not open

- **WHEN** a C-MOVE matches two instances and the destination refuses every connection
- **THEN** the final C-MOVE response has a Failure status and reports two failed sub-operations
- **AND** the Move SCP dialled the destination at most twice

#### Scenario: Uncompressed retrieve opens one association

- **WHEN** a C-MOVE matches only instances with native pixel data
- **THEN** the Move SCP opens exactly one destination association, as before this change

#### Scenario: Destination refuses the compressed transfer syntax

- **WHEN** the destination rejects the dedicated presentation context of a lossy instance, or of an instance that
  the library cannot decompress
- **THEN** the Move SCP counts that sub-operation as failed and sends no C-STORE for it
- **AND** the Move SCP continues with the next matched instance

#### Scenario: Destination refuses the replacement association

- **WHEN** the destination refuses the association that proposes a new compressed pair, and later instances of the
  retrieve have native pixel data
- **THEN** the Move SCP counts the instance of that pair as failed
- **AND** the Move SCP sends the later instances over an association that proposes only the pairs that the destination
  accepted before

#### Scenario: Cancel during a retrieve with more than one destination association

- **WHEN** the requestor sends a C-CANCEL after the Move SCP opened a second destination association
- **THEN** the final C-MOVE response has the Cancel status with the counts so far
- **AND** the Move SCP released every destination association that it opened

### Requirement: Retrieve responses report progress and failures

A final C-GET or C-MOVE response with a Failure, Warning or Cancel status SHALL carry the Failed SOP Instance UID List
(0008,0058) of the failed sub-operations when at least one sub-operation failed. A final response SHALL have a Failure
status when every sub-operation failed. A Pending response SHALL carry Number of Remaining Sub-operations when the
handler supplies the total number of matches, and a final response SHALL NOT carry it.

#### Scenario: One sub-operation fails

- **WHEN** a retrieve matches three instances and the receiver answers a failure status for the second
- **THEN** the final response has the Warning status
- **AND** its data set holds a Failed SOP Instance UID List with the SOP Instance UID of the second instance only

#### Scenario: Handler supplies the total

- **WHEN** a handler reports three matches and yields three instances
- **THEN** the Pending responses report two, one and zero remaining sub-operations
- **AND** the final response holds no remaining count

#### Scenario: Handler supplies no total

- **WHEN** a handler does not report the number of matches
- **THEN** the Pending responses hold no remaining count
