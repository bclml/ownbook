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
vgchange --quiet --activate n oldvg; mdadm --stop /dev/md77; losetup --detach "$la" "$lb"
truncate --size 4G "$dir/big-drive.img"
echo 'label: gpt
type=linux' | sfdisk --quiet "$dir/big-drive.img" # with a part, as drives are sold
l=$(losetup --partscan --find --show "$dir/big-drive.img"); udevadm settle
mkfs.ext4 -q -L BigDrive "${l}p1"; losetup --detach "$l"
