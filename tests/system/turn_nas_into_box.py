"""Starts the real YourBook stick in a virtual NAS and goes through every step:
set up without a screen, keep the old disks, look inside, replace, and bring
the files back. Needs root and QEMU.

    turn_nas_into_box.py YOURBOOK STICK.img DISKS-FOLDER CODE
"""
import hashlib, json, os, socket, subprocess, sys, tempfile, time

from helper import Computer, check

yourbook, stick, disks, code = sys.argv[1:]
old = [f"{disks}/old-a.img", f"{disks}/old-b.img"]
log = open("machine.log", "w")


def fingerprint(path):
    with open(path, "rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


before = [fingerprint(p) for p in old]
command = ["qemu-system-x86_64", "-m", "2048", "-smp", "2", "-display", "none", "-serial", "stdio",
           "-monitor", "unix:machine.monitor,server,nowait",
           "-drive", f"file={stick},format=raw,if=none,id=stick", "-device", "qemu-xhci",
           "-device", "usb-storage,drive=stick,bootindex=0", "-device", "ahci,id=sata"]
for n, (path, serial) in enumerate(zip([*old, f"{disks}/big-drive.img"], ["OLD-A", "OLD-B", "BIG"])):
    command += ["-drive", f"file={path},format=raw,if=none,id=d{n}", "-device", f"ide-hd,bus=sata.{n},drive=d{n},serial={serial}"]
command += ["-nic", "user,model=e1000e,hostfwd=tcp:127.0.0.1:14751-:4751"]
if os.access("/dev/kvm", os.W_OK):
    command += ["-enable-kvm", "-cpu", "host"]
if os.environ.get("UEFI"):
    command += ["-bios", "/usr/share/ovmf/OVMF.fd"]
nas = subprocess.Popen(command, stdin=subprocess.DEVNULL, stdout=log, stderr=log)

pc = Computer(yourbook, nas)
call, until = pc.call, pc.until

try:
    pc.link(code)
    call("setup", {"name": "Ana", "password": "ana's password"})
    me = call("page")["person"]

    status = call("machine")
    print(json.dumps(status, indent=1), flush=True)
    check("finds the old disks and the drive, and not the stick", sorted(d.get("serial", "") for d in status["disks"]) == ["BIG", "OLD-A", "OLD-B"])
    drive = [v for v in status["volumes"] if "BigDrive" in v["name"]]
    check("offers the drive", len(drive) == 1)
    call("machine-keep", {"volume": drive[0]["id"]})

    def settled():
        s = call("machine")
        if s.get("problem"):
            raise SystemExit("problem: " + s["problem"])
        return None if s.get("busy") else s

    status = until("the old disks to be kept and opened", settled)
    print(json.dumps(status, indent=1))
    check("opens the RAID, LVM and Btrfs", [f["name"] for f in status["inside"] if not f.get("problem")] == ["volume1"])
    check("nothing stands in the way", status["waiting"] == [])
    check("the old disks are untouched", [fingerprint(p) for p in old] == before)

    call("machine-show", {"name": "volume1"})
    shown = until("the old files in the library", lambda: (i := call("library?limit=100")["items"]) and len(i) >= 2 and i)
    check("with the film", any(i["name"] == "film.mp4" for i in shown))

    try:
        call("machine-replace", {"words": "yes please"})
        raise SystemExit("FAILED: erased after the wrong words")
    except RuntimeError:
        pass
    call("machine-replace", {"words": status["words"]})
    until("the new storage, and a restart", lambda: not call("page")["ready"])
    until("signing in again", lambda: call("signin", {"id": me, "password": "ana's password"}) == {})
    status = until("the copy to open again", lambda: (s := settled()) and s["finished"] and s["inside"] and s)
    call("machine-copy", {"name": "volume1"})
    until("the old files in the box", lambda: [v for v in call("versions")["versions"] if v["files"] >= 3])
except BaseException:
    # The machine's screen shows what it is doing, and its own code if it made one.
    try:
        with socket.socket(socket.AF_UNIX) as monitor:
            monitor.connect("machine.monitor")
            monitor.sendall(b"screendump screen-nas.ppm\n")
            time.sleep(3)
    except OSError as e:
        print("no picture of the screen:", e, flush=True)
    raise
finally:
    for program in (pc.program, nas):
        program.terminate()
        program.wait(30)

# The disks really changed, and can still be made again from the copy.
check("the old disks became storage", all(fingerprint(p) != b for p, b in zip(old, before)))
at = tempfile.mkdtemp()
subprocess.run(["mount", "-o", "ro,noload,loop,offset=1048576", f"{disks}/big-drive.img", at], check=True)  # its only part; the power just went
try:
    kept = json.load(open(f"{at}/ownbook-old-disks/old-disks.json"))
    for n, k in enumerate(kept, 1):
        to = f"{disks}/back-{n}.img"
        subprocess.run([yourbook, "old-disks", "put-back", "-from", f"{at}/ownbook-old-disks", "-number", str(n), "-to", to], check=True, stdout=subprocess.DEVNULL)
        check(f"{k['serial']} comes back exactly", fingerprint(to) == before[["OLD-A", "OLD-B"].index(k["serial"])])
finally:
    subprocess.run(["umount", at], check=True)
