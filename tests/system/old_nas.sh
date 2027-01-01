#!/bin/bash
# Makes the disks of a pretend old NAS in folder $1: RAID 1, with LVM and Btrfs
# on top, files, and an earlier version of one of them. This is how common NAS
# brands arrange their disks. Also makes an empty drive for the copy.
set -euo pipefail
dir=$1; mkdir -p "$dir"
a=$dir/old-a.img; b=$dir/old-b.img
truncate --size 400M "$a" "$b"
la=$(losetup --find --show "$a"); lb=$(losetup --find --show "$b")
mdadm --create /dev/md77 --run --level=1 --raid-devices=2 --metadata=1.2 --homehost=oldnas "$la" "$lb"
pvcreate --quiet /dev/md77; vgcreate --quiet oldvg /dev/md77; lvcreate --quiet --yes --extents 100%FREE --name volume1 oldvg
mkfs.btrfs --quiet --label volume1 /dev/oldvg/volume1
at=$(mktemp -d); mount /dev/oldvg/volume1 "$at"
mkdir -p "$at/photos/Beach" "$at/@backups"
echo "first version" >"$at/photos/letter.txt"
btrfs subvolume snapshot -r "$at" "$at/@backups/monday" >/dev/null
echo "second version" >"$at/photos/letter.txt"
head --bytes 60M /dev/urandom >"$at/photos/Beach/film.mp4"
umount "$at"
vgchange --quiet --activate n oldvg; mdadm --stop /dev/md77
# The newest kernels fill in a field that no old NAS has, and that older kernels
# refuse. Empty it again, and correct the sum over the description (version 1.2).
python3 - "$la" "$lb" <<'PYTHON'
import struct, sys
for path in sys.argv[1:]:
    with open(path, "r+b") as f:
        f.seek(4096)
        b = bytearray(f.read(4096))
        assert struct.unpack_from("<I", b)[0] == 0xA92B4EFC
        size = 256 + 2 * struct.unpack_from("<I", b, 220)[0]
        def total():
            b[216:220] = bytes(4)
            n = sum(struct.unpack_from(f"<{size // 4}I", b)) + (struct.unpack_from("<H", b, size - 2)[0] if size % 4 else 0)
            return ((n & 0xFFFFFFFF) + (n >> 32)) & 0xFFFFFFFF
        old = struct.unpack_from("<I", b, 216)[0]
        assert total() == old, "the sum is made another way"
        b[224:256] = bytes(32)
        struct.pack_into("<I", b, 216, total())
        f.seek(4096)
        f.write(b)
PYTHON
losetup --detach "$la" "$lb"
truncate --size 4G "$dir/big-drive.img"
echo 'label: gpt
type=linux' | sfdisk --quiet "$dir/big-drive.img" # with a part, as drives are sold
l=$(losetup --partscan --find --show "$dir/big-drive.img"); udevadm settle
mkfs.ext4 -q -L BigDrive "${l}p1"; losetup --detach "$l"
