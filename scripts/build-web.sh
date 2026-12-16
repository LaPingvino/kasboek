#!/bin/sh
# Build the WASM GUI for GitHub Pages into ${1:-_site}, Accolade-style:
# same web/index.html as `kasboek gui`, core compiled to WebAssembly.
set -eu
cd "$(dirname "$0")/.."
out=${1:-_site}
mkdir -p "$out"
cp web/index.html sample.journal "$out/"
GOOS=js GOARCH=wasm CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' \
  -o "$out/kasboek.wasm" ./cmd/kasboek-wasm
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" "$out/" 2>/dev/null ||
  cp "$(go env GOROOT)/misc/wasm/wasm_exec.js" "$out/"
ls -lh "$out"
