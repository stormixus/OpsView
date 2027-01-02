#!/bin/bash
# Build the network host and the Blood application as one distribution.
set -eo pipefail
cd "$(dirname "$0")"
target=$1
dest=$2
[[ -n "$target" ]] || target=$(go env GOOS)
[[ -n "$dest" ]] || dest=../build/bin
sed 's/^namespace opsmedia$/namespace opswall/' ../media/fragment.blood > fragment.blood
blood check
blood lint
mkdir -p "$dest"
tags="-s -w -X main.Version=${VERSION:-dev} ${VIEWER_LDFLAGS:-}"
lic="$dest/licenses"
mkdir -p "$lic"
cp ../media/media-licenses.txt "$lic/"
root=$(dirname "$(command -v blood)")
if [[ -f "$root/../THIRD-PARTY-NOTICES.md" ]]; then root="$root/.."; fi
if [[ ! -f "$root/THIRD-PARTY-NOTICES.md" ]]; then root="$HOME/.blood/toolchains/v0.0.30"; fi
cp "$root"/{LICENSE,THIRD-PARTY-NOTICES.md,UNICODE-LICENSE.txt} "$lic/"
if [[ "$target" == darwin ]]; then
  app="$dest/opsview-viewer.app"
  bin="$app/Contents/MacOS"
  ui="$bin/OpsView.app"
  mkdir -p "$ui/Contents/MacOS" "$ui/Contents/Resources" "$app/Contents/Resources"
  cp -R "$lic" "$app/Contents/Resources/"
  cp Info.plist "$app/Contents/"
  cp UI.plist "$ui/Contents/Info.plist"
  if [[ -f ../appicon.png && ( ! -f ../build/darwin/icon.icns || ../appicon.png -nt ../build/darwin/icon.icns ) ]]; then
    mkdir -p ../build/darwin
    icons=$(mktemp -d)/App.iconset
    mkdir -p "$icons"
    for size in 16 32 128 256 512; do
      sips -z "$size" "$size" ../appicon.png --out "$icons/icon_${size}x${size}.png" >/dev/null
      sips -z "$((size*2))" "$((size*2))" ../appicon.png --out "$icons/icon_${size}x${size}@2x.png" >/dev/null
    done
    iconutil -c icns "$icons" -o ../build/darwin/icon.icns
    rm -rf "$icons"
  fi
  if [[ -f ../build/darwin/icon.icns ]]; then
    cp ../build/darwin/icon.icns "$app/Contents/Resources/iconfile.icns"
    cp ../build/darwin/icon.icns "$ui/Contents/Resources/iconfile.icns"
  fi
  go build -ldflags="$tags" -o "$bin/opsview-viewer" ..
  blood build -o "$ui/Contents/MacOS/opsview-ui"
  # Keep the same app identity as the installed viewer for macOS network permissions.
  identity=${OPSVIEW_SIGN_IDENTITY:-}
  installed=/Applications/opsview-viewer.app
  if [[ -z "$identity" && -d "$installed" ]] && codesign --verify --strict "$installed" 2>/dev/null; then
    authority=$(codesign -dv --verbose=4 "$installed" 2>&1 | sed -n 's/^Authority=\(Developer ID Application: .*\)$/\1/p')
    if [[ -n "$authority" ]]; then
      identity=$(security find-identity -v -p codesigning | awk -F'"' -v name="$authority" '$2 == name {split($1,a," "); print a[2]; exit}')
    fi
  fi
  if [[ -n "$identity" && "$identity" != "-" ]]; then
    codesign --force --options runtime --timestamp=none --sign "$identity" "$ui"
    codesign --force --options runtime --timestamp=none --sign "$identity" "$app"
  else
    echo "Ad-hoc signing: macOS may block WebRTC UDP. Set OPSVIEW_SIGN_IDENTITY for a stable local signature." >&2
    codesign --force --sign - "$ui"
    codesign --force --sign - "$app"
  fi
  codesign --verify --deep --strict "$app"
  exit
fi
if [[ "$target" == linux ]]; then
  go build -ldflags="$tags" -o "$dest/opsview-viewer" ..
  blood build -o "$dest/opsview-ui"
  exit
fi
[[ "$target" == windows ]] || exit 1
export BLOOD_CPU=x86-64
# The launcher and the native window both need a PE icon.
resource=../opsview_icon_windows_amd64.syso
[[ ! -e "$resource" ]] || { echo "Existing file at $resource" >&2; exit 1; }
trap 'rm -f "$resource"' EXIT
go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -ico opsview.ico -o "$resource"
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="$tags -H windowsgui" -o "$dest/opsview-viewer.exe" ..
rm -f "$resource"
trap - EXIT
if [[ $(go env GOOS) == windows ]]; then
  blood build -o "$dest/opsview-ui.exe"
  # Ship the app-local Visual C++ runtime from the installed VS redistributables.
  vs=$("/c/Program Files (x86)/Microsoft Visual Studio/Installer/vswhere.exe" -latest -products '*' -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath | tr -d '\r')
  MSYS2_ARG_CONV_EXCL="*" cmd.exe /d /c build-video.cmd "$vs" "$(cygpath -aw "$dest")"
  crt=$(find "$(cygpath -u "$vs")/VC/Redist/MSVC" -ipath '*/x64/Microsoft.VC*.CRT/vcruntime140.dll' | grep -iv '/onecore/\|/debug_nonredist/\|/spectre/' | sort -V | tail -1)
  cp "$crt" "$dest/vcruntime140.dll"
  exit
fi

x86_64-w64-mingw32-g++ -std=c++17 -O2 -shared -static -s video_win.cpp -o "$dest/opsview-video.dll" \
  -ld3d11 -ldxgi -lole32 -lmfplat -lmfuuid -lwmcodecdspuuid -ldxguid -luuid

# Blood emits Windows LLVM IR together with the matching Win32/D3D12 UI C sources.
dest=$(cd "$dest" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
blood build --target x86_64-pc-windows-msvc --emit ir -o "$work/ir"
# The IR export can omit the app icon. Append only the resource records,
# skipping the 32-byte null header of the second .res file.
if ! x86_64-w64-mingw32-windres -J res -O rc "$work/ir/blood0.res" | grep 'Type: group icon' >/dev/null; then
  printf '1 ICON "opsview.ico"\n' | x86_64-w64-mingw32-windres -J rc -O res -o "$work/icon.res"
  tail -c +33 "$work/icon.res" >> "$work/ir/blood0.res"
fi
cd "$work/ir"
mkdir obj
root=$(dirname "$(x86_64-w64-mingw32-gcc -print-file-name=libkernel32.a)")/..
for src in native/*/{pipe.c,linux/*.c,win/*.c}; do
  [[ -f "$src" ]] || continue
  clang --target=x86_64-w64-windows-gnu --sysroot="$root" -O3 -std=c23 \
    -DWIN32_LEAN_AND_MEAN -DNOMINMAX -DUNICODE -D_UNICODE -DCOBJMACROS \
    -march=x86-64 -c "$src" -o "obj/$(basename "$src").o"
done
printf '%s\n' *.ll | xargs -P 6 -I{} clang -c -O3 -march=x86-64 \
  -ffp-contract=off -Wno-override-module --target=x86_64-pc-windows-msvc '{}' -o 'obj/{}.o'
# GNU ld does not interpret MSVC /alternatename directives. Resolve Blood's
# runtime defaults and use MinGW's equivalent x64 stack probe.
grep -q '/alternatename:blood_restore_abnormal_exit_async=__blood_default_blood_restore_abnormal_exit_async' *-rt.ll
for obj in obj/*.ll.o; do
  x86_64-w64-mingw32-objcopy --remove-section=.drectve \
    --redefine-sym __chkstk=___chkstk_ms \
    --redefine-sym blood_restore_abnormal_exit=__blood_default_blood_restore_abnormal_exit \
    --redefine-sym blood_restore_abnormal_exit_async=__blood_default_blood_restore_abnormal_exit_async "$obj"
done
x86_64-w64-mingw32-windres -J res -O coff blood0.res obj/res.o
x86_64-w64-mingw32-gcc -mwindows -static -Wl,--stack,8388608 -o "$dest/opsview-ui.exe" obj/*.o \
  -ld3d12 -ldxgi -ldwrite -ldcomp -ldwmapi -limm32 -lole32 -loleaut32 -ldxguid \
  -luser32 -lgdi32 -lsynchronization -lbcrypt -lws2_32 -lucrt
