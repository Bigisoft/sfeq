#!/bin/sh
# check-server.sh MODULE SERVER.txt: takes the sound server and its debug
# information from Jolla, checks that they are the files that were looked at
# and belong together, and compares the layout with the text's and MODULE's.
set -e
module=$1 text=$2
here=$(cd "$(dirname "$0")" && pwd)
dir=$(mktemp -d)
from=$(sed -n 's/^from: //p' "$text")
sed -n 's/^rpm: //p' "$text" | while read -r sum name; do
    curl -sSfL --retry 3 -o "$dir/$name" "$from/$(echo "$name" | sed 's/+/%2B/g')"
    echo "$sum  $dir/$name" | sha256sum -c -
    (cd "$dir" && rpm2cpio "$name" | cpio -idm --quiet)
done
sed -n 's/^libpulsecore: //p' "$text" | while read -r sum name; do
    echo "$sum  $dir/$name" | sha256sum -c -
done
lib=$(find "$dir" -name 'libpulsecore-*.so') debug=$(find "$dir" -name 'libpulsecore-*.debug')
id() { readelf -n "$1" | sed -n 's/.*Build ID: //p'; }
[ -n "$(id "$lib")" ] && [ "$(id "$lib")" = "$(id "$debug")" ]
echo "the debug information belongs to $(id "$lib")"
python3 "$here/layout.py" "$debug" "$text" "$module"
# a function the server does not have would end it when it is called; it has
# its own, and those of the system that it calls itself
have=$(find "$dir" \( -name 'libpulsecore-*.so' -o -name 'libpulsecommon-*.so' -o -name 'libpulse.so.0' \) -exec readelf -W --dyn-syms {} + | awk '$7 != "UND" || $8 ~ /@GLIBC_/ {sub(/@.*/, "", $8); print $8}')
readelf -W --dyn-syms "$module" | awk '$7 == "UND" && $8 != "" {sub(/@.*/, "", $8); print $8}' | while read -r f; do
    echo "$have" | grep -qx "$f" || { echo "the sound server has no $f"; exit 1; }
done
echo "the server has every function the module calls"
rm -rf "$dir"
