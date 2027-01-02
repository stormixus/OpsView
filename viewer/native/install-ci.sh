#!/usr/bin/env bash
# Install the exact compiler used for the checked-in package lock.
set -euo pipefail
case "$1" in
  darwin) platform=macos-arm64.tar.gz ;;
  linux) platform=linux-x86_64.tar.gz ;;
  windows) platform=windows-x86_64.zip ;;
  *) exit 1 ;;
esac
archive="blood-0.0.30-$platform"
url=https://github.com/anomalyco/blood/releases/download/v0.0.30
cd "$(mktemp -d)"
curl --fail --location --retry 3 "$url/SHA256SUMS.txt" -o sums
curl --fail --location --retry 3 "$url/$archive" -o "$archive"
grep -F "  $archive" sums > expected
if command -v sha256sum >/dev/null; then sha256sum -c expected; else shasum -a 256 -c expected; fi
if [[ "$1" == windows ]]; then
  powershell.exe -NoProfile -Command "Expand-Archive -Path '$archive' -DestinationPath ."
else
  tar xzf "$archive"
fi
tool=$(find "$PWD" -type f \( -name blood -o -name blood.exe \) | head -1)
test -n "$tool"
"$tool" --version
bin=$(dirname "$tool")
if [[ "$1" == windows ]]; then bin=$(cygpath -w "$bin"); fi
echo "$bin" >> "$GITHUB_PATH"
