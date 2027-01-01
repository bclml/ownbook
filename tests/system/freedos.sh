#!/bin/bash
# Gets FreeDOS and makes a floppy that only starts it: FOLDER/boot.img, and the
# driver for an old network card. Needs curl, unzip and mtools.
#
#   tests/system/freedos.sh FOLDER
set -euo pipefail
mkdir -p "$1"; to=$(realpath "$1")
cd "$(mktemp -d)"
at=https://www.ibiblio.org/pub/micro/pc-stuff/freedos/files
curl -fsSL --retry 3 -o freedos.zip $at/distributions/1.3/official/FD13-FloppyEdition.zip
curl -fsSL --retry 3 -o crynwr.zip $at/repositories/1.3/net/crynwr.zip
sha256sum --quiet -c <<'SUMS'
75a4e11a7fce6f124e20927b3022b4b715a2a3f7324c5f5bfea42d90d80eb072  freedos.zip
fd18758586d3efa7cf9cd9a69f3b61a79f2d5d5f46a97cc781a66bd28a5b5ec2  crynwr.zip
SUMS
unzip -qo freedos.zip -d freedos
boot=$(find freedos -ipath '*144*' -iname 'x86boot.img')
unzip -qjCo crynwr.zip '*/ne2000.com' -d driver
mv driver/* "$to/NE2000.COM"
all() { mdir -/ -b -i "$boot" ::; }
mcopy -n -i "$boot" "$(all | grep -i '/command.com$' | head -1)" command.com
all | grep -v '/$' | grep -iv 'kernel.sys$' | xargs -d '\n' -n 1 mdel -i "$boot"
mcopy -o -i "$boot" command.com ::COMMAND.COM
cp "$boot" "$to/boot.img"
