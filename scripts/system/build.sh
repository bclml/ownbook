#!/bin/bash
# Builds the Ownbook system: a disk image for a USB stick that turns a NAS or
# another 64-bit PC into an Ownbook box. Run it as root on Debian or Ubuntu:
#
#   scripts/system/build.sh OWNBOOK-PROGRAM OUTPUT.img
#
# The stick has three parts:
#   1  FAT    what Windows shows; "ownbook prepare" writes here
#   2  ext4   the system (Debian)
#   3  ext4   ownbook-data: the box's own files, until it has better storage
#
# Needs: mmdebstrap dosfstools e2fsprogs fdisk grub-pc-bin grub-efi-amd64-bin
set -euo pipefail
program=$(realpath "$1"); image=$(realpath -m "$2")
here=$(dirname "$(realpath "$0")")
work=$(mktemp -d); loop=
clean() { # the empty folder in /tmp is left behind
  mountpoint -q "${work:?}/root/boot/stick" && umount "${work:?}/root/boot/stick"
  mountpoint -q "${work:?}/root" && umount "${work:?}/root"
  [ -z "$loop" ] || losetup --detach "$loop"
}
trap clean EXIT

truncate --size 4G "$image"
# The old kind of partition table starts on both old (BIOS) and new (UEFI) machines.
sfdisk --quiet "$image" <<'TABLE'
label: dos
start=2048, size=512M, type=c, bootable
size=2560M, type=83
type=83
TABLE
loop=$(losetup --partscan --find --show "$image")
udevadm settle
mkfs.vfat -F 32 -n OWNBOOK "${loop}p1" >/dev/null
mkfs.ext4 -q -L ownbook-system "${loop}p2"
mkfs.ext4 -q -L ownbook-data "${loop}p3"
mkdir "$work/root"
mount "${loop}p2" "$work/root"

mmdebstrap --variant=minbase --components=main,non-free-firmware --include="$(tr '\n' ',' <"$here/packages" | sed 's/,$//')" \
  trixie "$work/root" "deb http://deb.debian.org/debian trixie main non-free-firmware" \
  "deb http://security.debian.org/debian-security trixie-security main non-free-firmware"

cp -r "$here/files/." "$work/root/"
install -m 755 "$program" "$work/root/usr/local/bin/ownbook"
chmod 755 "$work/root/usr/local/lib/ownbook/"* "$work/root/etc/initramfs-tools/hooks/ownbook"
in_root() { chroot "$work/root" "$@"; }
echo ownbook >"$work/root/etc/hostname"
echo "Ownbook system" >"$work/root/etc/ownbook-system"
cat >"$work/root/etc/fstab" <<'TABLE'
LABEL=ownbook-system / ext4 noatime,errors=remount-ro 0 1
LABEL=OWNBOOK /boot/stick vfat noatime,umask=077,nofail 0 2
TABLE
mkdir -p "$work/root/boot/stick"
# No passwords: nobody can sign in to the system itself, only to Ownbook.
in_root passwd --lock root >/dev/null
in_root systemctl enable --quiet ownbook ownbook-storage systemd-networkd systemd-resolved systemd-timesyncd
# Nothing may put old disks together or open them by itself.
in_root systemctl mask --quiet mdmonitor.service lvm2-monitor.service mdcheck_start.timer mdcheck_continue.timer mdmonitor-oneshot.timer
in_root update-initramfs -u >/dev/null

mount "${loop}p1" "$work/root/boot/stick"
mkdir -p "$work/root/boot/stick/grub"
# The names in / are fixed links, so the start menu survives updates.
cat >"$work/root/boot/stick/grub/grub.cfg" <<'MENU'
set timeout=3
serial --unit=0 --speed=115200
terminal_output console serial
menuentry "Ownbook" {
  search --no-floppy --label ownbook-system --set=root
  linux /vmlinuz root=LABEL=ownbook-system ro quiet panic=10 raid=noautodetect console=ttyS0,115200 console=tty0
  initrd /initrd.img
}
MENU
grub-install --target=i386-pc --boot-directory="$work/root/boot/stick" --modules="part_msdos fat ext2" "$loop"
grub-install --target=x86_64-efi --removable --no-nvram --efi-directory="$work/root/boot/stick" --boot-directory="$work/root/boot/stick"
cp "$here/stick.txt" "$work/root/boot/stick/READ ME.txt"
sync
