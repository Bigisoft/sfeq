#!/bin/bash
# test_uninstall.sh RPM: what the package leaves in the folders of the users when
# it goes. As root, on a machine that is thrown away: it adds two users.
set -eu
script=$(mktemp)
rpm -qp --qf '%{POSTUN}' "$1" > "$script"
grep -q service.log "$script"
useradd -m sfeqtest1; useradd -m sfeqtest2
safe=$(mktemp -d); chmod 755 "$safe"
fill() {
    for u in sfeqtest1 sfeqtest2; do runuser -u $u -- mkdir -p /home/$u/.cache/sfeq; done
    runuser -u sfeqtest1 -- mkdir -p /home/sfeqtest1/.config/sfeq
    runuser -u sfeqtest1 -- touch /home/sfeqtest1/.config/sfeq/{route-failed,guard.json,hdvoice,settings.json} /home/sfeqtest1/.cache/sfeq/service.log
    # the second one points somewhere it may not write
    touch "$safe"/{route-failed,guard.json,hdvoice}
    runuser -u sfeqtest2 -- mkdir -p /home/sfeqtest2/.config
    runuser -u sfeqtest2 -- ln -sfn "$safe" /home/sfeqtest2/.config/sfeq
    runuser -u sfeqtest2 -- touch /home/sfeqtest2/.cache/sfeq/service.log
}
left() { (cd "$safe"; echo *); }
fill
rm -f /home/*/.config/sfeq/guard.json # what it did before: this must show the harm
[ "$(left)" = "hdvoice route-failed" ] || { echo "the test shows nothing: $(left)"; exit 1; }
fill
sh "$script" 0
[ "$(left)" = "guard.json hdvoice route-failed" ] || { echo "files of root are gone, left: $(left)"; exit 1; }
rest=$(find /home/sfeqtest1/.config/sfeq /home/sfeqtest1/.cache/sfeq /home/sfeqtest2/.cache/sfeq -type f)
[ "$rest" = /home/sfeqtest1/.config/sfeq/settings.json ] || { echo "left behind: $rest"; exit 1; }
fill
sh "$script" 1
[ -e /home/sfeqtest1/.cache/sfeq/service.log ] || { echo "an update takes the log away"; exit 1; }
echo "uninstall: ok"
