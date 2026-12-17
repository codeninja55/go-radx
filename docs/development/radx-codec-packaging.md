# ADR: Ship radx with full codec support

**Status:** Accepted. [COR-161](https://linear.app/coroslabs/issue/COR-161/decide-how-the-released-radx-binary-gets-its-codecs)

## Context

The previous `radx` archives used `CGO_ENABLED=0`. Those builds decode and encode native and RLE Lossless pixel data. They can read and preserve recognized compressed datasets, but cannot render or transcode their pixels without the required decoder. JPEG Lossless and JPEG 2000 inputs occur in clinical workflows that need those operations.

The [DICOM codec matrix](../conformance/dicom.md#tier-3-compressed-jpeg-family-negotiated-always-pixel-codec-optional-via-cgo) lists the optional cgo codecs and distinguishes decoding from encoding. The Go library already keeps these codecs opt-in through separate build tags.

## Decision

Replace the pure-Go `radx` release archives with full cgo builds. The release workflow targets Linux, macOS, and Windows on both amd64 and arm64. It does not publish a pure-Go archive.

The full build enables `dicom_libjpeg`, `dicom_charls`, and `dicom_openjpeg`. It links libjpeg-turbo, CharLS, and OpenJPEG statically, so users do not need to install those libraries. This does not require statically linking operating system libraries. Full means all currently implemented optional codecs, not every DICOM transfer syntax or an encoder for every decoder.

Release notes must state the supported targets and codec limits. Users can check the capabilities of their actual binary with [`radx --version`](../reference/cli.md#global-flags-and-output-contract).

## Reasons and alternatives

Users can decode JPEG-family images with the release binary without a compiler or system codec packages. Shipping one variant per target avoids maintaining, verifying, and signing a separate static variant. This reuses the existing codec implementations and leaves the library's default build unchanged.

- **Write or adopt pure Go decoders now.** Go's `image/jpeg` covers 8-bit JPEG decoding, not DICOM JPEG Lossless, JPEG-LS, JPEG 2000, or HTJ2K. Replacing all three native libraries would require substantial implementation or adoption work and bit-exact verification against reference decoders for medical pixel data. A focused pure Go JPEG Lossless spike remains possible later.
- **Keep only the static build and document its limits.** This keeps release operations simple but leaves released binaries unable to render or transcode JPEG Lossless or JPEG 2000 pixels. Documentation alone does not remove that limitation.

## Consequences

- Linux and macOS build on target-native runners. Linux builds and packaged binary checks run in pinned manylinux containers with glibc 2.28. Windows builds use pinned LLVM MinGW on Linux and run the packaged binary checks on native Windows runners. CharLS requires a C++ toolchain.
- Each full archive includes license notices and has two software bills of materials, a checksum entry, and build provenance. The Cosign signature covers the checksum manifest as a whole, not each archive individually.
- Pure-Go builds remain supported for Go library users and [local CLI builds](../reference/cli.md#build-radx-locally). They can read and preserve compressed datasets, but they cannot decode JPEG, JPEG-LS, JPEG 2000, or HTJ2K pixels.
- The release process must track the statically linked codec versions and their license notices. Updating a bundled library requires rebuilding and releasing the full binary.

## Implementation

- COR-210 and COR-212: Build the full binaries with libjpeg-turbo 3.1.4, CharLS 2.4.3, and OpenJPEG 2.5.4. Build Windows binaries for amd64 and arm64 with LLVM MinGW.
- COR-213: Package and sign the full archives. Publish only to a draft release, after the packaged binaries pass verification.
- COR-214: Verify the packaged binaries on native runners without installing codec libraries. Check the reported capabilities, decode DICOM fixtures, round-trip the lossless encoders, and inspect shared library dependencies.
- COR-211: Document targets and codec support in the release notes and [CLI download guidance](../reference/cli.md#download-radx).
