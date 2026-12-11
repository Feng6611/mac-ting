#!/bin/sh
set -eu

cd "$(dirname "$0")/.."
release=sherpa-onnx-v2.0.4-osx-universal2-shared-no-tts-lib
dest=resources/darwin/ting-asr
archive_sha=0f39ddf8f652b8753547c54e649190fdb406feb700e6c65df3ce0b19b30ebaa0
api_sha=19b09cf5e2f8b839567962493e0d40c44b8d1f2491b5aeaab50f7ce8c29c5f6b
runtime_sha=0181c2458590a90540a64ec218a78c9a4879f55747349253e54fa97d0d8de7eb

fingerprint() {
    shasum -a 256 < "$1" | cut -d ' ' -f 1
}

verify_libraries() {
    [ -f "$1/libsherpa-onnx-c-api.dylib" ] &&
    [ -f "$1/libonnxruntime.dylib" ] &&
    [ "$(fingerprint "$1/libsherpa-onnx-c-api.dylib")" = "$api_sha" ] &&
    [ "$(fingerprint "$1/libonnxruntime.dylib")" = "$runtime_sha" ]
}

work=$(mktemp -d "${TMPDIR:-/private/tmp}/ting-asr.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM
if [ -n "${TING_SHERPA_SOURCE_LIB:-}" ]; then
    source_dir=$TING_SHERPA_SOURCE_LIB
elif [ -z "${TING_SHERPA_ARCHIVE:-}" ] && verify_libraries "$dest"; then
    exit 0
else
    archive=${TING_SHERPA_ARCHIVE:-"$work/$release.tar.bz2"}
    if [ -z "${TING_SHERPA_ARCHIVE:-}" ]; then
        curl --fail --location --silent --show-error --retry 2 --output "$archive" \
            "https://github.com/k2-fsa/sherpa-onnx/releases/download/v2.0.4/$release.tar.bz2"
    fi
    if [ "$(fingerprint "$archive")" != "$archive_sha" ]; then
        echo "sherpa-onnx archive SHA-256 mismatch" >&2
        exit 1
    fi
    tar -xjf "$archive" -C "$work" \
        "$release/lib/libsherpa-onnx-c-api.dylib" "$release/lib/libonnxruntime.dylib"
    source_dir="$work/$release/lib"
fi

if ! verify_libraries "$source_dir"; then
    echo "sherpa-onnx dylib SHA-256 mismatch or missing file in $source_dir" >&2
    exit 1
fi
mkdir -p "$dest"
for file in libsherpa-onnx-c-api.dylib libonnxruntime.dylib; do
    cp "$source_dir/$file" "$dest/$file.tmp"
    mv -f "$dest/$file.tmp" "$dest/$file"
done
