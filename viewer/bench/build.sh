set -eu
root=$PWD
for variant in old new; do
  d="$root/bench/$variant"
  mkdir -p "$d"
  if [[ "$variant" == old ]]; then
    git -C .. archive v0.18.12 viewer/native | tar -x -C "$d" --strip-components=2
  else
    cp native/{*.blood,package.lock,*.c,*.ico} "$d/"
  fi
  sed 's/^namespace opsmedia$/namespace opswall/' media/fragment.blood > "$d/fragment.blood"
  python3 bench/instrument.py "$d"
  (cd "$d"; blood build -o opsview-ui.exe)
done
