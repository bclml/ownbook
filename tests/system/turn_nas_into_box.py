"""Starts the real Ownbook stick in a virtual NAS and goes through every step:
set up without a screen, keep the old disks, look inside, replace, and bring
the files back. Needs root and QEMU.

    turn_nas_into_box.py OWNBOOK STICK.img DISKS-FOLDER CODE
"""
import base64, hashlib, http.cookiejar, json, os, re, subprocess, sys, tempfile, time
import urllib.error, urllib.request

ownbook, stick, disks, code = sys.argv[1:]
old = [f"{disks}/old-a.img", f"{disks}/old-b.img"]
log = open("machine.log", "w")


def fingerprint(path):
    with open(path, "rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


before = [fingerprint(p) for p in old]
command = ["qemu-system-x86_64", "-m", "2048", "-smp", "2", "-display", "none", "-serial", "stdio",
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

pc = subprocess.Popen([ownbook, "run", "-no-tor", "-no-browser", "-home", tempfile.mkdtemp(), "-web", "127.0.0.1:14750",
                       "-home-listen", "127.0.0.1:14752"], stdout=subprocess.PIPE, text=True)
for line in pc.stdout:
    if found := re.search(r"http://\S+", line):
        address = found[0]
        break
web = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
web.open(address)


def call(path, body=None):
    data = None if body is None else json.dumps(body).encode()
    try:
        with web.open(urllib.request.Request("http://127.0.0.1:14750/api/" + path, data), timeout=60) as r:
            return json.load(r)
    except urllib.error.HTTPError as e:
        raise RuntimeError(f"{path}: {e.read().decode()}") from None


def until(what, done, seconds=150):
    end, last = time.time() + seconds, None
    while time.time() < end:
        if nas.poll() is not None:
            raise SystemExit(f"the machine stopped while waiting for {what}")
        try:
            if result := done():
                print("ok:", what, flush=True)
                return result
        except (RuntimeError, OSError) as e:
            last = e
        time.sleep(1)
    for path in ("library", "page"):  # says what the box sees
        print(path, json.dumps(call(path))[:3000], flush=True)
    raise SystemExit(f"waited too long for {what}: {last}")


def check(what, true):
    if not true:
        raise SystemExit("FAILED: " + what)
    print("ok:", what, flush=True)


try:
    parts = json.loads(base64.urlsafe_b64decode(code.split(":")[1] + "=="))
    parts["addresses"] = ["127.0.0.1:14751"]  # at home it is found by asking the network
    code = "ownbook-home:" + base64.urlsafe_b64encode(json.dumps(parts).encode()).decode().rstrip("=")
    until("the stick to start, and take the first code", lambda: call("link", {"code": code}) == {})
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
finally:
    for program in (pc, nas):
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
        subprocess.run([ownbook, "old-disks", "put-back", "-from", f"{at}/ownbook-old-disks", "-number", str(n), "-to", to], check=True, stdout=subprocess.DEVNULL)
        check(f"{k['serial']} comes back exactly", fingerprint(to) == before[["OLD-A", "OLD-B"].index(k["serial"])])
finally:
    subprocess.run(["umount", at], check=True)
