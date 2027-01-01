"""Starts the YourBook system from a folder on the disk of a virtual DOS computer,
sets it up, pulls the plug, and starts it again. Needs root, QEMU and mtools.

    start_from_dos.py YOURBOOK STICK.img.dos FOLDER-OF-freedos.sh
"""
import json, os, re, subprocess, sys, tempfile, time

from helper import PORT, Computer, check

yourbook, system, freedos = sys.argv[1:]
work = tempfile.mkdtemp()
floppy, disk = f"{work}/a.img", f"{work}/c.img"
partition = f"{disk}@@1M"
run = lambda *command, **more: subprocess.run(command, check=True, **more)

# A disk as DOS makes it, with a letter on it.
run("truncate", "--size", "3500M", disk)
run("sfdisk", "--quiet", disk, input=b"label: dos\nstart=2048, type=c, bootable\n")
run("mkfs.vfat", "-F", "32", "--offset", "2048", disk, str(3499 * 1024), stdout=subprocess.DEVNULL)
letter = b"Dear Ben,\r\n" * 5000
open(f"{work}/letter", "wb").write(letter)
run("mcopy", "-i", partition, f"{work}/letter", "::LETTER.TXT")
# The drive maker writes the first code into YOURBOOK.SED in the same way.
told = run(yourbook, "prepare", "-to", work, stdout=subprocess.PIPE, text=True).stdout
code = re.search(r"^yourbook-home:\S+", told, re.M)[0]
folder = f"{system}/YOURBOOK"
run("cp", f"{work}/ownbook-seed", f"{folder}/YOURBOOK.SED")
with open(f"{folder}/START.TXT", "ab") as f:  # so that this test can read along
    f.write(b"console=tty0\r\nconsole=ttyS0,115200\r\n")
run("mcopy", "-s", "-i", partition, folder, "::")
run("cp", f"{freedos}/boot.img", floppy)
for name, text in {"FDCONFIG.SYS": "FILES=20\r\nSHELL=A:\\COMMAND.COM A:\\ /E:512 /P=A:\\AUTOEXEC.BAT\r\n",
                   "AUTOEXEC.BAT": "C:\r\nCD \\YOURBOOK\r\nDIR\r\nYOURBOOK\r\n"}.items():
    open(f"{work}/{name}", "w", newline="").write(text)
    run("mcopy", "-o", "-i", floppy, f"{work}/{name}", "::")

log = open("machine.log", "w")


def start():
    command = ["qemu-system-i386", "-cpu", "pentium3", "-m", "1024", "-boot", "a", "-display", "none", "-serial", f"file:{work}/serial",
               "-monitor", "stdio", "-drive", f"if=floppy,format=raw,file={floppy}", "-drive", f"if=ide,format=raw,file={disk}",
               "-nic", f"user,model=e1000,hostfwd=tcp:127.0.0.1:{PORT}-:4751"]
    if os.access("/dev/kvm", os.W_OK):
        command.append("-enable-kvm")
    pc = subprocess.Popen(command, stdin=subprocess.PIPE, stdout=log, stderr=log, text=True)
    for n in range(20):  # "Press Ctrl+C to stay in DOS, or any key"
        for order in ("sendkey spc", f"screendump {os.getcwd()}/screen-{n}.ppm"):
            time.sleep(1)
            pc.stdin.write(order + "\n")
            pc.stdin.flush()
    return pc


def pull_the_plug(pc):
    pc.kill()
    pc.wait()
    log.write(open(f"{work}/serial", errors="replace").read())
    log.flush()


machine = start()
computer = Computer(yourbook, machine)
computer.trouble = lambda: "Rebooting automatically" in open(f"{work}/serial", errors="replace").read()
try:
    computer.link(code)
    computer.call("setup", {"name": "Ana", "password": "ana's password"})
    me = computer.call("page")["person"]
    computer.call("post", {"body": "Written on a DOS computer"})
    time.sleep(5)
    pull_the_plug(machine)
    machine = computer.machine = start()
    computer.until("signing in after pulling the plug", lambda: computer.call("signin", {"id": me, "password": "ana's password"}) == {}, 400)
    computer.until("the post", lambda: "Written on a DOS computer" in json.dumps(computer.call("page")))
finally:
    pull_the_plug(machine)
    computer.program.terminate()
    computer.program.wait(30)
size = int(re.search(r"DATA *IMG +([0-9 ]+?) +[0-9]{4}-", run("mdir", "-i", partition, "::YOURBOOK", stdout=subprocess.PIPE, text=True).stdout)[1].replace(" ", ""))
check("it took the room that FAT32 allows", size > 2500 << 20)
check("the files of DOS are as they were", run("mcopy", "-i", partition, "::LETTER.TXT", "-", stdout=subprocess.PIPE).stdout == letter)
