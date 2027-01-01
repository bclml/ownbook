//go:build attacktest

package tests

import (
	"archive/zip"
	"bytes"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/dos"
)

// TestRealDOS runs the real program on FreeDOS, on a virtual computer with an
// old network card. YOURBOOK_DOS is a folder with boot.img (a floppy that starts
// FreeDOS), NE2000.COM and OBSYNC.EXE. It needs mtools and qemu-system-i386.
func TestRealDOS(t *testing.T) {
	from := os.Getenv("YOURBOOK_DOS")
	if from == "" {
		t.Skip("YOURBOOK_DOS is not set")
	}
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	run := func(name string, arg ...string) {
		t.Helper()
		if out, err := exec.Command(name, arg...).CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, arg, err, out)
		}
	}
	gift := strings.Repeat("a gift from the box. ", 3000)
	to := newStore(t, "dos")
	s := must(dos.Open(in("state"), "127.0.0.1", testLock, dos.Keeper{Owner: "Ann", Store: func() (*backup.Store, error) { return to, nil },
		Open: func(string) (io.ReadSeekCloser, error) { return closer{bytes.NewReader([]byte(gift))}, nil }}))
	defer s.Close()
	c := must(s.Add("The 486"))
	check(t, s.Give(c.ID, "item", "gift.txt", int64(len(gift))))

	// The floppy it starts from, with what the page makes for this computer.
	check(t, os.WriteFile(in("a.img"), must(os.ReadFile(filepath.Join(from, "boot.img"))), 0o600))
	var disk bytes.Buffer
	check(t, s.Disk(&disk, c.ID, must(os.ReadFile(filepath.Join(from, "OBSYNC.EXE")))))
	z := must(zip.NewReader(bytes.NewReader(disk.Bytes()), int64(disk.Len())))
	for _, f := range z.File {
		data := must(io.ReadAll(must(f.Open())))
		if f.Name == "YOURBOOK.CFG" { // where QEMU puts this computer, and another drive
			data = []byte(strings.NewReplacer("BOX=127.0.0.1", "BOX=10.0.2.2", `BACKUP=C:\`, `BACKUP=B:\`, `INBOX=C:\`, `INBOX=B:\`).Replace(string(data)))
		}
		check(t, os.WriteFile(in(f.Name), data, 0o600))
		run("mcopy", "-o", "-i", in("a.img"), in(f.Name), "::")
	}
	check(t, os.WriteFile(in("FDCONFIG.SYS"), []byte("FILES=20\r\nSHELL=A:\\COMMAND.COM A:\\ /E:512 /P=A:\\AUTOEXEC.BAT\r\n"), 0o600))
	check(t, os.WriteFile(in("AUTOEXEC.BAT"), []byte(strings.Join([]string{"@ECHO OFF", "A:", "NE2000 0x60 10 0x300 >A:\\LOG.TXT",
		"OBSYNC >>A:\\LOG.TXT", "OBSYNC >>A:\\LOG.TXT", "SET X=DONE", "ECHO ALL%X% >A:\\END.TXT", ""}, "\r\n")), 0o600))
	run("mcopy", "-o", "-i", in("a.img"), in("FDCONFIG.SYS"), in("AUTOEXEC.BAT"), filepath.Join(from, "NE2000.COM"), "::")

	// The files of its owner.
	big := make([]byte, 150_001) // more than 16 bits can count
	rand.NewChaCha8([32]byte{}).Read(big)
	files := map[string]string{"LETTER.TXT": "Dear Ben,", "GAMES/DEEP/SAVE.DAT": string(big), "GAMES/EXACT.BIN": strings.Repeat("x", 2048), "EMPTY.TXT": ""}
	run("mformat", "-C", "-f", "1440", "-i", in("b.img"), "::")
	run("mmd", "-i", in("b.img"), "::GAMES", "::GAMES/DEEP")
	for name, text := range files {
		check(t, os.WriteFile(in("file"), []byte(text), 0o600))
		run("mcopy", "-i", in("b.img"), in("file"), "::"+name)
	}

	var screen bytes.Buffer
	pc := exec.Command("qemu-system-i386", "-cpu", "486", "-m", "8", "-boot", "a", "-display", "none", "-monitor", "stdio",
		"-drive", "if=floppy,format=raw,index=0,file="+in("a.img"), "-drive", "if=floppy,format=raw,index=1,file="+in("b.img"),
		"-netdev", "user,id=n", "-device", "ne2k_isa,netdev=n,iobase=0x300,irq=10")
	keys := must(pc.StdinPipe())
	pc.Stdout, pc.Stderr = &screen, &screen
	check(t, pc.Start())
	done := false
	for end := time.Now().Add(4 * time.Minute); !done && time.Now().Before(end); time.Sleep(time.Second) {
		done = bytes.Contains(must(os.ReadFile(in("a.img"))), []byte("ALLDONE"))
	}
	if !done {
		io.WriteString(keys, "screendump "+filepath.ToSlash(filepath.Join(from, "screen.ppm"))+"\n")
		time.Sleep(time.Second)
	}
	io.WriteString(keys, "quit\n")
	_ = pc.Wait()
	log, _ := exec.Command("mtype", "-i", in("a.img"), "::LOG.TXT").CombinedOutput()
	t.Logf("%s", log)
	if !done {
		t.Fatal("it never finished", screen.String())
	}
	all, _ := must2(to.Heads())
	if len(all) == 0 {
		t.Fatal("no backup arrived")
	}
	got := map[string]string{} // each run adds what is new
	for _, h := range all {
		maps.Copy(got, restoreAll(t, to, must(to.Snapshot(h.ID))))
	}
	for name, text := range files {
		if kept, ok := got["B/"+name]; !ok || kept != text {
			t.Errorf("%s: %d bytes of %d", name, len(kept), len(text))
		}
	}
	if came := must(exec.Command("mtype", "-i", in("b.img"), "::INBOX/GIFT.TXT").Output()); string(came) != gift {
		t.Errorf("the file for it: %d bytes of %d", len(came), len(gift))
	}
	if !strings.Contains(string(log), "1 files copied, 4 were there already, 0 not copied") {
		t.Error("the second run copied more than the new file")
	}
}
