#!/bin/sh
set -eu
cd "$(dirname "$0")"
if ! command -v wasm-ld >/dev/null && command -v rustc >/dev/null; then
    export BLOOD_WASM_LD="$(rustc --print sysroot)/lib/rustlib/$(rustc -vV | sed -n 's/^host: //p')/bin/gcc-ld/wasm-ld"
fi
blood check
blood lint
blood test --engine vm
blood build opsmedia --target wasm32-unknown-unknown --emit cdylib -o wasm/opsmedia.wasm
