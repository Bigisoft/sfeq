#!/bin/bash
# run.sh PREFIX SOURCE: the cases of module-guard-cases with a sound server
# built from SOURCE and installed in PREFIX, under valgrind.
set -e
prefix=$1 src=$2
here=$(cd "$(dirname "$0")" && pwd)
export XDG_RUNTIME_DIR HOME LC_ALL=C LD_LIBRARY_PATH=$prefix/lib:$prefix/lib/pulseaudio PATH=$prefix/bin:$PATH
XDG_RUNTIME_DIR=$(mktemp -d); HOME=$XDG_RUNTIME_DIR; cd "$HOME"
modules=$(dirname "$(find "$prefix" -name module-null-sink.so)")
inc="-I$src/build -I$src/build/src -I$src/src"
sh "$here/../build.sh" "$src" "$modules/module-sfeq-guard.so" gcc
gcc -O1 -g -shared -fPIC -Wall -Werror=implicit-function-declaration -DHAVE_CONFIG_H -DPA_MODULE_NAME=module_guard_cases $inc -o "$modules/module-guard-cases.so" "$here/module-guard-cases.c"
failed=0
check() { if [ "$2" = "$3" ]; then echo "ok   $1"; else echo "FAIL $1: $2, not $3"; failed=1; fi; }

server() {
    valgrind --quiet --error-exitcode=9 --leak-check=no --log-file=valgrind.txt \
        pulseaudio -n --daemonize=no --exit-idle-time=-1 --use-pid-file=no --disable-shm=yes --high-priority=no --log-level=notice --log-target=file:log.txt \
        -L "module-native-protocol-unix auth-anonymous=1 socket=$HOME/sock" -L "module-null-sink sink_name=a" -L "module-null-sink sink_name=b" \
        -L "module-remap-sink sink_name=f master=a" -L "module-always-sink" >server.txt 2>&1 &
    pid=$!
    export PULSE_SERVER=unix:$HOME/sock
    for _ in $(seq 100); do pactl info >/dev/null 2>&1 && break; sleep .3; done
    [ -z "$1" ] || pactl load-module module-sfeq-guard rev=1 >/dev/null
    [ -z "$2" ] || pactl set-default-sink "$2"
    for s in a a a a b f; do
        pacat --playback -d $s --latency-msec=200 </dev/zero >/dev/null 2>&1 &
    done
    sleep 4
}
# how many streams play on which output, our filter's own stream included
where() { sinks=$(pactl list short sinks); pactl list short sink-inputs | while read -r _ s _; do echo "$sinks" | awk -v s="$s" '$1==s {print $2}'; done | sort | uniq -c | tr -s ' \n' ' ' | sed 's/^ //; s/ $//'; }
rescued() { pactl list modules | sed -n 's/.*sfeq.guard.rescued = "\(.*\)"/\1/p'; }
stop() {
    kill $pid 2>/dev/null || true; rc=0; wait $pid || rc=$?
    check "$1: no wrong use of memory, clean end" "$rc $(wc -c <valgrind.txt)" "0 0"
    [ "$rc $(wc -c <valgrind.txt)" = "0 0" ] || cat valgrind.txt log.txt server.txt
    wait || true
}

case_() { # NAME WHERE RESCUED
    case $1 in late) server "" b ;; *) server guard ;; esac
    check "$1: before" "$(where)" "5 a 1 b 1 f"
    case $1 in default-gone*) pactl set-default-sink f ;; esac
    pactl load-module module-guard-cases "$1" >/dev/null || true
    sleep 1
    check "$1: after" "$(where)" "$2"
    check "$1: put back" "$(rescued)" "$3"
    # and a stream can still be moved and played
    kill -0 $pid 2>/dev/null || cat valgrind.txt log.txt
    id=$(pactl list short sink-inputs | awk '$3!="-" {print $1; exit}') || true
    pactl move-sink-input "$id" b >/dev/null 2>&1 || true
    stop "$1"
}
case_ left "5 a 1 b 1 f" 5
case_ normal "6 b 1 f" 0
case_ some "2 a 4 b 1 f" 2
case_ output-gone "6 a 1 f" 1
case_ stream-gone "4 a 1 b 1 f" 4
case_ filter "5 a 1 b 1 f" 6
case_ filter-gone "5 a 1 b" 5
case_ default-gone1 "6 auto_null" 7
case_ default-gone2 "6 auto_null" 7
case_ unload "5 a 1 b 1 f" ""
case_ twice "6 b 1 f" 6
# where they came from is not known then: all go to the default output
case_ late "7 b" 6

# unloading it while streams move all the time
server guard
for _ in $(seq 15); do
    pactl list short sink-inputs | awk '$3!="-" {print $1}' | while read -r i; do (pactl move-sink-input "$i" b; pactl move-sink-input "$i" a) >/dev/null 2>&1 & done || true
    pactl unload-module module-sfeq-guard || true; pactl load-module module-sfeq-guard rev=2 >/dev/null || true
done
sleep 2
check "loading and unloading while streams move" "$(pactl list short modules | grep -c sfeq-guard) $(rescued)" "1 0"
second=refused; pactl load-module module-sfeq-guard rev=3 >/dev/null 2>&1 && second=loaded; check "a second one" $second refused
stop "loading and unloading"
exit $failed
