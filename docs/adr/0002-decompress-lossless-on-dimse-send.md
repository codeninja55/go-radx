---
status: accepted
---

# A DIMSE send decompresses lossless pixel data when the peer refuses its transfer syntax

PS3.5 section 10.1 requires senders to support the Default Transfer Syntax subject to its stated waivers: pixel data
that the sender holds only in lossy form, and decompressed pixel data that is too long for the Default Transfer
Syntax. ADR 0001 failed every such send, so a lossless file did not conform. The maintainer decided on 17 December
2026 that the library conforms to PS3.5 section 10.1.

When the peer declines the declared lossless syntax, go-radx sends a decompressed copy over an accepted
little-endian uncompressed context when the build and configured limits permit. Otherwise the send fails with a
typed cause.

When the peer accepted no presentation context with the declared transfer syntax, a C-STORE, including a C-GET or
C-MOVE sub-operation, now does the following:

- For a lossless declared transfer syntax, it sends a decompressed copy in an accepted uncompressed presentation
  context of the SOP Class. Decompression of lossless data keeps every pixel value.
- For a lossy declared transfer syntax, it fails with the typed error of ADR 0001 before any PDU leaves.

This ADR supersedes ADR 0001 for lossless pixel data. ADR 0001 still holds for lossy pixel data.

## Consequences

- The conversion is visible. `dimse.WithStoreSentTransferSyntax` reports the transfer syntax in use, and
  `radx store` writes it in each per-file result.
- The caller's data set is unchanged. The library sends a copy.
- The send fails with the typed error, and the error carries the cause, in these cases: the build has no decoder
  for the transfer syntax, the decompressed pixel data is over the limit of the AE (256 MiB for one instance by
  default) or too long for a 32-bit length, the decoded frames do not match the Image Pixel attributes, several
  frames of 1-bit samples end inside a byte, or a sequence item holds encapsulated Pixel Data (for example a
  compressed icon).
- Only the 32-bit length is the size waiver of the standard. A missing decoder, the limit of the AE and the other
  cases are limits of this implementation, so such a send does not conform.
- The fallback uses a little-endian uncompressed context only. The decoders give little-endian samples.
- A pure-Go build decodes RLE Lossless only. The JPEG, JPEG-LS and JPEG 2000 decoders need the optional CGo build
  tags. Without them, a lossless file in those syntaxes still fails for a peer that refuses its transfer syntax.
- The stored object at the peer has another transfer syntax than the source. Its pixel values are the same.
