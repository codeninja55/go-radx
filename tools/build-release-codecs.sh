#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
work=$1
prefix=$2

mkdir -p "$work" "$prefix/licenses"
work="$(cd "$work" && pwd)"
prefix="$(cd "$prefix" && pwd)"

pin() {
  sed -n "s/^codec\.$1\.$2=//p" "$root/tools/versions"
}

build() {
  local codec=$1 version=$2 url=$3 license=$4
  shift 4
  local tarball="$work/$codec-$version.tar.gz"
  local source="$work/$codec-$version-src"
  local expected
  expected=$(pin "$codec" sha256)
  test "${#expected}" -eq 64
  if [[ ! -f "$tarball" ]]; then
    curl -fsSL --retry 3 --retry-delay 5 -o "$tarball" "$url"
  fi
  if command -v sha256sum >/dev/null; then
    printf '%s  %s\n' "$expected" "$tarball" | sha256sum -c -
  else
    printf '%s  %s\n' "$expected" "$tarball" | shasum -a 256 -c -
  fi
  mkdir -p "$source"
  tar -xzf "$tarball" --strip-components=1 -C "$source"
  if [[ -n ${RADX_WINDOWS_CPU:-} ]]; then
    set -- -DCMAKE_SYSTEM_NAME=Windows "-DCMAKE_SYSTEM_PROCESSOR=$RADX_WINDOWS_CPU" "$@"
  fi
  cmake -S "$source" -B "$source/build" -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_POLICY_VERSION_MINIMUM=3.5 -DCMAKE_INSTALL_PREFIX="$prefix" \
    -DCMAKE_INSTALL_LIBDIR=lib -DCMAKE_POSITION_INDEPENDENT_CODE=ON "$@"
  cmake --build "$source/build" --parallel 4
  cmake --install "$source/build"
  cp "$source/$license" "$prefix/licenses/$codec.txt"
}

version=$(pin openjpeg version)
build openjpeg "$version" "https://github.com/uclouvain/openjpeg/archive/refs/tags/$(pin openjpeg tag-prefix)$version.tar.gz" LICENSE \
  -DBUILD_SHARED_LIBS=OFF -DBUILD_STATIC_LIBS=ON -DBUILD_CODEC=OFF -DBUILD_TESTING=OFF
# OpenJPEG 2.5.4 may prefix CMake's already formed -lpthread flag with another -l.
sed -i.bak 's/-l-lpthread/-lpthread/g' "$prefix/lib/pkgconfig/libopenjp2.pc"
rm "$prefix/lib/pkgconfig/libopenjp2.pc.bak"

version=$(pin libjpeg-turbo version)
build libjpeg-turbo "$version" "https://github.com/libjpeg-turbo/libjpeg-turbo/releases/download/$version/libjpeg-turbo-$version.tar.gz" LICENSE.md \
  -DENABLE_SHARED=OFF -DENABLE_STATIC=ON
cp "$work/libjpeg-turbo-$version-src/README.ijg" "$prefix/licenses/libjpeg-turbo-README.ijg"

version=$(pin charls version)
build charls "$version" "https://github.com/team-charls/charls/archive/refs/tags/$version.tar.gz" LICENSE.md \
  -DBUILD_SHARED_LIBS=OFF
if [[ "$(uname -s)" == Linux && -z ${RADX_WINDOWS_CPU:-} ]]; then
  printf '\nLibs.private: -lstdc++\n' >> "$prefix/lib/pkgconfig/charls.pc"
fi
