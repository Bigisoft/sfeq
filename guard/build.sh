#!/bin/sh
# build.sh SOURCE OUT COMPILER...: builds the module for the sound server whose
# source (a checkout of the tag below) is in SOURCE. Only headers are used; that
# they give the same layout as the phone's binary is what layout.py checks.
#   https://github.com/sailfishos/pulseaudio, tag sailfish/17.0+git2
set -e
src=$1 out=$2; shift 2
here=$(cd "$(dirname "$0")" && pwd)
inc=$(mktemp -d)
mkdir -p "$inc/pulse"
cat > "$inc/config.h" <<'E'
#define PACKAGE "pulseaudio"
#define PACKAGE_VERSION "17.0"
#define HAVE_SYS_SOCKET_H 1
#define HAVE_ATOMIC_BUILTINS 1
#define HAVE_ATOMIC_BUILTINS_MEMORY_MODEL 1
E
# only a pointer of this library is in the structs
echo 'typedef struct lt__handle *lt_dlhandle;' > "$inc/ltdl.h"
sed -e 's/@PA_API_VERSION@/12/; s/@PA_PROTOCOL_VERSION@/35/; s/@PA_MAJOR@/17/; s/@PA_MINOR@/0/; s/@PACKAGE_VERSION@/17.0/' "$src/src/pulse/version.h.in" > "$inc/pulse/version.h"
! grep -q '@' "$inc/pulse/version.h"
"$@" -std=gnu11 -O2 -g -fPIC -shared -Wall -Wextra -Wno-unused-parameter -Werror=implicit-function-declaration -Werror=incompatible-pointer-types \
    -DHAVE_CONFIG_H -D_GNU_SOURCE -DPA_MODULE_NAME=module_sfeq_guard -I"$inc" -I"$src/src" -o "$out" "$here/module-sfeq-guard.c"
rm -rf "$inc"
