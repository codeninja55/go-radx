# ADR: Package radx with static and full codec builds

**Status:** Accepted. Release pipeline implementation is pending. [COR-161](https://linear.app/coroslabs/issue/COR-161/decide-how-the-released-radx-binary-gets-its-codecs)

## Context

GoReleaser builds the current `radx` archives with `CGO_ENABLED=0`. The CLI can decode and encode native and RLE Lossless pixel data. It can also read and preserve recognized compressed datasets, but it cannot render or transcode their pixels when the required decoder is absent. JPEG Lossless and JPEG 2000 inputs occur in clinical workflows that need those operations.

The [DICOM codec matrix](../conformance/dicom.md#tier-3-compressed-jpeg-family-negotiated-always-pixel-codec-optional-via-cgo) lists the optional cgo codecs and distinguishes decoding from encoding. The Go library already keeps these codecs opt-in through separate build tags.

## Decision

Keep the existing static `radx` build on all current targets. Add a separate `full` cgo build alongside it for all current Linux and macOS targets: `linux/amd64`, `linux/arm64`, `darwin/amd64`, and `darwin/arm64`. Defer only the Windows full builds.

The full build enables `dicom_libjpeg`, `dicom_charls`, and `dicom_openjpeg`. It links libjpeg-turbo, CharLS, and OpenJPEG statically, so users do not need to install those libraries. This does not require statically linking operating system libraries. Full means all currently implemented optional codecs, not every DICOM transfer syntax or an encoder for every decoder. Go library consumers keep the existing opt-in build tags.

Keep the existing static archive names and use distinct names for full archives. Release notes must state each build's codec limits and list the available targets. Users can check the capabilities of their actual binary with [`radx --version`](../reference/cli.md#global-flags-and-output-contract).

## Reasons and alternatives

The hybrid release lets users keep the current portable build or choose the fuller codec set without a compiler or system codec packages. It reuses the existing codec implementations and leaves the library's default build unchanged.

- **Write or adopt pure Go decoders now.** Go's `image/jpeg` covers 8-bit JPEG decoding, not DICOM JPEG Lossless, JPEG-LS, JPEG 2000, or HTJ2K. Replacing all three native libraries would require substantial implementation or adoption work and bit-exact verification against reference decoders for medical pixel data. A focused pure Go JPEG Lossless spike remains possible later.
- **Keep only the static build and document its limits.** This keeps release operations simple but leaves released binaries unable to render or transcode JPEG Lossless or JPEG 2000 pixels. Documentation alone does not remove that limitation.

## Consequences

- The current Ubuntu cross-build job does not provide C and C++ toolchains and static libraries for the full target matrix. Full builds need target-native runners or a verified cross-toolchain, such as Zig, with the target libraries built for static linking. CharLS also needs a C++ toolchain.
- The first rollout grows the release from six archives to ten. Each additional archive needs both software bill of materials formats, a checksum entry, and build provenance. The existing Cosign signature covers the checksum manifest as a whole, not each archive individually. Adding both Windows full builds later would double the per-archive artifacts compared with the current static-only release.
- The release process must track the statically linked codec versions and their license notices. Updating a bundled library requires rebuilding and releasing the full binary.

## Follow-up work

1. Build the full radx variant for linux/amd64, linux/arm64, darwin/amd64, and darwin/arm64 with pinned static libjpeg-turbo, CharLS, and OpenJPEG dependencies.
2. Publish distinct full archives alongside the unchanged static archives, with codec license notices, software bills of materials, signed checksums, and provenance.
3. Test the packaged binaries on clean target systems: verify the reported codec capabilities, exercise pixel decoding and the supported lossless encoders with DICOM fixtures, and check that no shared codec libraries are required.
4. Update the release notes and download guidance to identify each variant's targets and codec limits when the full archives ship.
5. Evaluate and add full archives for Windows after the initial rollout.
