#!/usr/bin/env bash
set -euo pipefail

release=$1
target=$2
fixtures="$(cd "$(dirname "${BASH_SOURCE[0]}")/../testdata/dicom" && pwd)"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

ext=tar.gz
binary=radx
if [[ "$target" == windows-* ]]; then
  release=$(cygpath -u "$release")
  ext=zip
  binary=radx.exe
fi
archives=("$release"/radx_*_"${target/-/_}.$ext")
[[ ${#archives[@]} == 1 && -f ${archives[0]} ]]
archive=${archives[0]}
(
  cd "$release"
  if [[ "$target" == darwin-* ]]; then
    shasum -a 256 -c ./*_checksums.txt
  else
    sha256sum -c ./*_checksums.txt
  fi
)
for format in cyclonedx spdx; do
  test -s "$archive.$format.sbom.json"
done
if [[ "$ext" == zip ]]; then
  RADX_ARCHIVE="$(cygpath -w "$archive")" RADX_EXTRACT_DIR="$(cygpath -w "$work")" \
    powershell.exe -NoProfile -NonInteractive -Command \
      "\$ErrorActionPreference = 'Stop'; Expand-Archive -LiteralPath \$env:RADX_ARCHIVE -DestinationPath \$env:RADX_EXTRACT_DIR"
else
  tar -xzf "$archive" -C "$work"
fi
for license in radx.txt charls.txt libjpeg-turbo.txt libjpeg-turbo-README.ijg openjpeg.txt; do
  test -s "$work/licenses/$license"
done

radx="$work/$binary"
case "$target" in
  linux-*)
    dependencies=$(ldd "$radx")
    glibc=$(readelf --version-info "$radx" | grep -Eo 'GLIBC_[0-9.]+' | sort -Vu | tail -1)
    printf 'Newest required glibc symbol version: %s\n' "$glibc"
    [[ "$(printf '%s\n' "$glibc" GLIBC_2.28 | sort -V | tail -1)" == GLIBC_2.28 ]]
    ;;
  darwin-*) dependencies=$(otool -L "$radx") ;;
  windows-*)
    dependencies=$(llvm-objdump -p "$radx" | awk '/DLL Name:/ { print $3 }')
    test -n "$dependencies"
    if printf '%s\n' "$dependencies" | grep -Eiv '^(kernel32\.dll|api-ms-win-crt-[[:alnum:]-]+\.dll)$'; then
      echo "Unexpected non-system Windows DLL" >&2
      exit 1
    fi
    ;;
  *) exit 1 ;;
esac
printf '%s\n' "$dependencies"
if printf '%s\n' "$dependencies" | grep -Ei 'lib(turbojpeg|jpeg|charls|openjp2)|not found'; then
  echo "Unexpected codec or unresolved dependency" >&2
  exit 1
fi

"$radx" --version 2>"$work/version"
printf '%s\n' 'Packaged codec capabilities:'
cat "$work/version"
for syntax in 1 1.99 2 5 4.80 4.90; do
  grep -Fq "(1.2.840.10008.1.2.$syntax): decode=true, encode=true" "$work/version"
done
grep -Fq '(1.2.840.10008.1.2): decode=true, encode=true' "$work/version"
for syntax in 50 51 57 70 81 91 201 202 203; do
  grep -Fq "(1.2.840.10008.1.2.4.$syntax): decode=true, encode=false" "$work/version"
done

"$radx" render --output-dir "$work/decoded" \
  "$fixtures/SC_rgb_small_odd_jpeg.dcm" "$fixtures/JPGExtended.dcm" \
  "$fixtures/JPGLosslessP14SV1_1s_1f_8b.dcm" "$fixtures/MR_small_jpeg_ls_lossless.dcm" \
  "$fixtures/JPEGLSNearLossless_08.dcm" \
  "$fixtures/HTJ2KLossless_08_RGB.dcm" "$fixtures/HTJ2K_08_RGB.dcm"
"$radx" transcode --to ExplicitVRLittleEndian --output-dir "$work/decoded" "$fixtures/liver_j2k.dcm"

fixture=SC_rgb_expb.dcm
"$radx" transcode --to ExplicitVRLittleEndian --output-dir "$work/source" "$fixtures/$fixture"
source="$work/source/$fixture"
for syntax in RLELossless JPEGLSLossless JPEG2000Lossless; do
  "$radx" transcode --to "$syntax" --output-dir "$work/$syntax" "$source"
  "$radx" transcode --to ExplicitVRLittleEndian --output-dir "$work/$syntax-native" "$work/$syntax/$fixture"
  cmp "$source" "$work/$syntax-native/$fixture"
done
echo "Packaged codec checks passed for $target"
