#!/bin/bash
# Builds the YourBook system: a disk image for a USB stick that turns a NAS or
# another PC into a YourBook box. Run it as root on Debian or Ubuntu:
#
#   [ARCH=amd64|i386|arm64] scripts/system/build.sh YOURBOOK-PROGRAM OUTPUT.img
#
# For i386 it also makes OUTPUT.img.dos, a folder that starts from DOS.
# It makes OUTPUT.img for a whole stick, and OUTPUT.img.slot, which holds only
# the system and updates boxes that already run it.
#
# The stick has four parts:
#   1  FAT    what Windows shows, the start menu, and ownbook-seed (see src/flash)
#   2  ext4   ownbook-a: the system (Debian)
#   3  ext4   ownbook-b: room for the next version of the system (see src/slots)
#   4  ext4   ownbook-data: the box's own files, until it has better storage
#
# arm64 is for the Raspberry Pi 3, 4 and 5. Their own firmware starts them, not
# GRUB, so they use the kernel and firmware of Raspberry Pi, and the folders a
# and b in the FAT part. Build it on an arm64 computer.
#
# The system itself is never changed while it runs. Everything that changes is
# in memory or in the fourth part.
#
# Needs: mmdebstrap debian-archive-keyring dosfstools e2fsprogs fdisk grub-common grub-pc-bin
# grub-efi-amd64-bin, and for i386 also grub-efi-ia32-bin squashfs-tools
# arch-test, and LOADER=OBSTART.EXE, which is made from src/dos/start.
# For arm64 instead of grub: curl gpg
set -euo pipefail
# Nobody else sees what is mounted here. Otherwise a service that starts
# meanwhile can keep a copy of it, and then the parts can't be checked.
[ -n "${OWN_MOUNTS:-}" ] || OWN_MOUNTS=1 exec unshare --mount --propagation private /bin/bash "$0" "$@"
arch=${ARCH:-amd64}
program=$(realpath "$1"); image=$(realpath -m "$2")
here=$(dirname "$(realpath "$0")")
case $arch in
  amd64) release=trixie; kernel=linux-image-amd64; efi=x86_64-efi ;;
  # Debian 13 has no kernel for 32-bit computers any more; Debian 12 does.
  i386) release=bookworm; kernel=linux-image-686; efi=i386-efi ;;
  arm64) release=trixie; kernel=linux-image-rpi-v8,raspi-firmware; efi= ;;
  *) echo "unknown ARCH $arch" >&2; exit 1 ;;
esac
packages=$kernel$(grep -v '^#' "$here/packages" | sed 's/^/,/' | tr -d '\n')
[ "$arch" = i386 ] || packages+=$(grep -v '^#' "$here/packages-big" | sed 's/^/,/' | tr -d '\n')
[ "$arch" != arm64 ] || packages=$(sed 's/,[^,]*intel[^,]*//g' <<<"$packages") # no Pi has Intel graphics
work=$(mktemp -d); loop=
clean() { # the empty folder in /tmp is left behind
  if mountpoint -q "${work:?}/root"; then
    umount --recursive "${work:?}/root" || { findmnt --submounts "$work/root"; fuser --verbose --mount "$work/root"; } || true
  fi
  [ -z "$loop" ] || losetup --detach "$loop"
}
trap clean EXIT

[ "$arch" != i386 ] || [ -s "${LOADER:-}" ] || { echo "LOADER is missing: OBSTART.EXE, from src/dos/start" >&2; exit 1; }
truncate --size 7G "$image"
# The old kind of partition table starts on both old (BIOS) and new (UEFI) machines.
sfdisk --quiet "$image" <<'TABLE'
label: dos
start=2048, size=512M, type=c, bootable
size=2900M, type=83
size=2900M, type=83
type=83
TABLE
loop=$(losetup --partscan --find --show "$image")
udevadm settle
mkfs.vfat -F 32 -n YOURBOOK "${loop}p1" >/dev/null
mkfs.ext4 -q -L ownbook-new "${loop}p2"
mkfs.ext4 -q -L ownbook-new "${loop}p3"
mkfs.ext4 -q -L ownbook-data "${loop}p4"
mkdir "$work/root"
mount "${loop}p2" "$work/root"

# Debian's keys are named here, because not every mmdebstrap finds them by itself.
keys=
for k in /usr/share/keyrings/debian-archive-keyring.{gpg,pgp}; do
  if [ -z "$keys" ] && [ -s "$k" ]; then keys=$k; fi
done
[ -n "$keys" ] || { echo "install debian-archive-keyring first" >&2; exit 1; }
sources=("deb [signed-by=$keys] http://deb.debian.org/debian $release main non-free-firmware"
  "deb [signed-by=$keys] http://security.debian.org/debian-security $release-security main non-free-firmware")
if [ "$arch" = arm64 ]; then
  curl --fail --silent --show-error --location https://archive.raspberrypi.com/debian/raspberrypi.gpg.key | gpg --dearmor >"$work/pi.gpg"
  sources+=("deb [signed-by=$work/pi.gpg] http://archive.raspberrypi.com/debian $release main")
fi
mmdebstrap --architectures="$arch" --variant=minbase --components=main,non-free-firmware --include="$packages" \
  "$release" "$work/root" "${sources[@]}"
# What it mounted in there can be left over, with parts of its own.
for m in sys dev proc; do
  if mountpoint -q "$work/root/$m"; then umount --recursive "$work/root/$m"; fi
done
mount -t proc proc "$work/root/proc"

cp -r "$here/files/." "$work/root/"
install -m 755 "$program" "$work/root/usr/local/bin/yourbook"
chmod 755 "$work/root/usr/local/lib/yourbook/"* "$work/root/etc/initramfs-tools/hooks/yourbook" "$work/root/etc/initramfs-tools/scripts/local-top/yourbook-dos"
in_root() { chroot "$work/root" "$@"; }
echo yourbook >"$work/root/etc/hostname"
echo "YourBook system" >"$work/root/etc/yourbook-system"
cat >"$work/root/etc/fstab" <<'TABLE'
LABEL=YOURBOOK /boot/stick vfat noatime,umask=077,nofail 0 2
tmpfs /tmp tmpfs nosuid,nodev,mode=1777 0 0
TABLE
mkdir -p "$work/root/boot/stick" "$work/root/srv/yourbook"
: >"$work/root/etc/machine-id" # made new in memory at every start
# No passwords: nobody can sign in to the system itself, only to YourBook.
in_root passwd --lock root >/dev/null
in_root systemctl enable --quiet yourbook yourbook-storage yourbook-try yourbook-screen systemd-networkd systemd-resolved systemd-timesyncd
in_root systemctl mask --quiet getty@tty1.service
# Nothing may put old disks together or open them by itself.
in_root systemctl mask --quiet mdmonitor.service lvm2-monitor.service mdcheck_start.timer mdcheck_continue.timer mdmonitor-oneshot.timer
in_root systemctl mask --quiet smartmontools.service apt-daily.timer apt-daily-upgrade.timer
in_root update-initramfs -u >/dev/null
umount "$work/root/proc"
rm -rf "${work:?}/root/var/cache/apt/archives" "${work:?}/root/var/lib/apt/lists"

mount "${loop}p1" "$work/root/boot/stick"
# The drive maker fills this in while it writes a stick. It is written first, so
# it is in one piece. The size is SeedSize in src/flash.
{ printf 'ownbook-seed: empty until a drive is made\n'; head -c 65536 /dev/zero; } | head -c 65536 >"$work/root/boot/stick/ownbook-seed"
sync
if [ "$arch" = arm64 ]; then
  # The firmware of the Pi reads config.txt, or tryboot.txt once after a restart
  # that asks for it. That is how a new system gets one try. See src/slots.
  stick=$work/root/boot/stick
  cp "$work"/root/boot/firmware/{bootcode.bin,start*.elf,fixup*.dat} "$stick/"
  /bin/bash "$work/root/usr/local/lib/yourbook/pi-files" "$work/root" "$stick" a
  printf 'os_prefix=a/\narm_64bit=1\nkernel=vmlinuz\ninitramfs initrd.img followkernel\nenable_uart=1\ndtparam=sd_poll_once=on\n' >"$stick/config.txt"
else
mkdir -p "$work/root/boot/stick/grub"
grub-editenv "$work/root/boot/stick/grub/grubenv" create
grub-editenv "$work/root/boot/stick/grub/grubenv" set slot=a try=
# The names in / are fixed links, so the start menu survives updates.
cat >"$work/root/boot/stick/grub/grub.cfg" <<'MENU'
set timeout=3
serial --unit=0 --speed=115200
terminal_output console serial
set slot=a
load_env
set use=$slot
set trying=
if [ -n "$try" ]; then
  # A new system gets one try. This note is gone before it starts, so if it
  # doesn't work, the next start uses the old one.
  set use=$try
  set trying=ownbook.try
  set try=
  save_env try
fi
function start {
  search --no-floppy --label ownbook-$1 --set=root
  linux /vmlinuz root=LABEL=ownbook-$1 ro quiet panic=10 raid=noautodetect systemd.volatile=state $2 console=ttyS0,115200 console=tty0
  initrd /initrd.img
}
menuentry "YourBook" { start $use $trying }
menuentry "YourBook, system A" { start a }
menuentry "YourBook, system B" { start b }
MENU
grub-install --target=i386-pc --boot-directory="$work/root/boot/stick" --modules="part_msdos fat ext2" "$loop"
grub-install --target=$efi --removable --no-nvram --efi-directory="$work/root/boot/stick" --boot-directory="$work/root/boot/stick"
fi
cp "$here/stick.txt" "$work/root/boot/stick/READ ME.txt"
umount "$work/root/boot/stick"
if [ "$arch" = i386 ]; then
  dos=$image.dos/YOURBOOK
  mkdir -p "$dos"
  cp "$(readlink -f "$work/root/vmlinuz")" "$dos/VMLINUZ" 2>/dev/null || cp "$work"/root/boot/vmlinuz-* "$dos/VMLINUZ"
  cp "$work"/root/boot/initrd.img-* "$dos/INITRD"
  mksquashfs "$work/root" "$dos/SYSTEM.SQF" -quiet -no-progress -comp zstd -e boot
  for f in "$here/../dos/"*; do sed 's/$/\r/' "$f" >"$dos/$(basename "$f")"; done
  cp "$LOADER" "$dos/OBSTART.EXE"
  { printf 'ownbook-seed: empty until a drive is made\n'; head -c 65536 /dev/zero; } | head -c 65536 >"$dos/YOURBOOK.SED"
fi
umount "$work/root"
for p in /proc/[0-9]*; do # says what would be in the way
  if grep -qs "${loop}p2 " "$p/mountinfo"; then echo "still used by $(tr '\0' ' ' <"$p/cmdline") ($p)" >&2; fi
done
e2fsck -fp "${loop}p2" || [ $? -le 1 ]
# It is called ownbook-new until it is in its place and was checked.
cp --sparse=always "${loop}p2" "$image.slot"
chmod 644 "$image.slot" # not only for root
e2label "${loop}p2" ownbook-a
sync
