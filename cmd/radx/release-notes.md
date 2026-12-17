Download the `radx` CLI archive for your system:

- Linux: `linux_amd64` (x86-64) or `linux_arm64` (AArch64). Requires glibc 2.28 or later.
- macOS: `darwin_amd64` (Intel) or `darwin_arm64` (Apple silicon).
- Windows: `windows_amd64` (x86-64) or `windows_arm64` (Arm64).

Each archive includes native, RLE Lossless, JPEG, JPEG-LS, JPEG 2000 and HTJ2K pixel decoding. Native, RLE Lossless, JPEG-LS Lossless and JPEG 2000 Lossless also support encoding. JPEG, lossy JPEG-LS and JPEG 2000, and HTJ2K are decode-only. Run `radx --version` to see support by DICOM transfer syntax.

The codec libraries are statically linked. You do not need to install them separately. Their license notices are in the archive.

Verify the SHA-256 checksum of your archive against the release checksum manifest. Verify that manifest with `cosign verify-blob --bundle` and its accompanying Sigstore bundle. Each archive has CycloneDX and SPDX software bills of materials. The archives, checksum manifest and SBOMs carry build provenance.
