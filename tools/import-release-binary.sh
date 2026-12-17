#!/usr/bin/env bash
set -euo pipefail

# GoReleaser's OSS builder cannot fetch native builds from other runners.
# Reuse its target matrix and packaging without recompiling those builds.
[[ $1 == build ]]
binary=radx
if [[ "$GOOS" == windows ]]; then
  binary=radx.exe
fi
while (($#)); do
  if [[ $1 == -o ]]; then
    install -m 755 "$RADX_PREBUILT/$GOOS-$GOARCH/$binary" "$2"
    exit 0
  fi
  shift
done
exit 1
