#!/bin/sh
set -eu

cd "$(dirname "$0")/.."
sh scripts/fetch-sherpa.sh
dest=resources/darwin/ting-asr
work=$(mktemp -d "${TMPDIR:-/private/tmp}/ting-asr.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM

for arch in arm64 amd64; do
    CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -trimpath -o "$work/ting-asr-$arch" ./cmd/ting-asr
done
lipo -create "$work/ting-asr-arm64" "$work/ting-asr-amd64" -output "$work/ting-asr"
codesign --force --sign - "$work/ting-asr"
mv -f "$work/ting-asr" "$dest/ting-asr"
