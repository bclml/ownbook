// Package slots updates the YourBook system. There are two copies of it on the
// stick, A and B. A new version goes into the one that isn't running, and is
// started once to try it. If YourBook runs well, it stays; if the machine hangs,
// restarts or YourBook doesn't answer, the next start uses the old one again.
//
// GRUB, which starts the machine, reads two notes from its own small file:
// "slot" is the copy that works, and "try" is the one to start just once. GRUB
// erases "try" before it starts anything, so a failed try needs no help.
package slots

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// These match scripts/system.
const (
	notes    = "/boot/stick/grub/grubenv"
	goodFile = "/run/yourbook/good" // tells yourbook-try that all is well
	newLabel = "ownbook-new"        // on a copy that isn't ready to start yet
	size     = 1024
	title    = "# GRUB Environment Block\n"
)

func read(file string) (map[string]string, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for line := range strings.Lines(string(data)) {
		if key, value, ok := strings.Cut(strings.TrimRight(line, "\n"), "="); ok && !strings.HasPrefix(line, "#") {
			out[key] = value
		}
	}
	return out, nil
}

// write changes the notes in place. GRUB needs the file to stay exactly this
// long and where it is on the disk.
func write(file string, all map[string]string) error {
	var b bytes.Buffer
	b.WriteString(title)
	for _, key := range []string{"slot", "try"} {
		fmt.Fprintf(&b, "%s=%s\n", key, all[key])
	}
	if b.Len() > size {
		return errors.New("the notes are too long")
	}
	b.Write(bytes.Repeat([]byte("#"), size-b.Len()))
	f, err := os.OpenFile(file, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(b.Bytes(), 0)
	return errors.Join(err, f.Sync(), f.Close())
}

func running() (string, error) {
	data, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		return "", err
	}
	for _, word := range strings.Fields(string(data)) {
		if slot, ok := strings.CutPrefix(word, "root=LABEL=ownbook-"); ok && (slot == "a" || slot == "b") {
			return slot, nil
		}
	}
	return "", errors.New("can't tell which copy of the system is running")
}

func other(slot string) string {
	if slot == "a" {
		return "b"
	}
	return "a"
}

// Running names the copy in use, for people.
func Running() string {
	slot, err := running()
	if err != nil {
		return ""
	}
	return strings.ToUpper(slot)
}

// Good says that this copy works. YourBook calls it once its page answers.
func Good() error {
	slot, err := running()
	if err != nil {
		return err
	}
	if isPi() {
		if err := piKeep(slot); err != nil {
			return err
		}
		return os.WriteFile(goodFile, nil, 0o600)
	}
	all, err := read(notes)
	if err != nil {
		return err
	}
	if all["slot"] != slot || all["try"] != "" {
		if err := write(notes, map[string]string{"slot": slot}); err != nil {
			return err
		}
	}
	return os.WriteFile(goodFile, nil, 0o600)
}

// Install writes a new system into the copy that isn't running, checks it, and
// chooses it for one try at the next start.
func Install(ctx context.Context, image, _ string) error {
	slot, err := running()
	if err != nil {
		return err
	}
	to := other(slot)
	// From here until the end, the next start must use what is running now.
	if isPi() {
		err = piForget()
	} else {
		err = write(notes, map[string]string{"slot": slot})
	}
	if err != nil {
		return err
	}
	device := ""
	for _, label := range []string{"ownbook-" + to, newLabel} {
		out, err := exec.CommandContext(ctx, "blkid", "--match-token", "LABEL="+label, "--output", "device").Output()
		if found := strings.Fields(string(out)); err == nil && len(found) == 1 {
			device = found[0]
		} else if len(found) > 1 {
			return errors.New("two drives look like the system; take one out")
		}
	}
	if device == "" {
		return errors.New("the place for the new system was not found")
	}
	if err := copyTo(ctx, image, device); err != nil {
		return err
	}
	// The image is called ownbook-new, so that it can't be mistaken for a
	// finished one. It gets its name last.
	if out, err := exec.CommandContext(ctx, "e2label", device, "ownbook-"+to).CombinedOutput(); err != nil {
		return fmt.Errorf("name the new system: %s", strings.TrimSpace(string(out)))
	}
	if isPi() {
		return piTry(ctx, device, to)
	}
	return write(notes, map[string]string{"slot": slot, "try": to})
}

func copyTo(ctx context.Context, image, device string) error {
	in, err := os.Open(image)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(device, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer out.Close()
	room, err := out.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		return err
	}
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if info.Size() > room {
		return errors.New("the new system is too big for this stick; make a new one")
	}
	sum := sha256.New()
	buffer := make([]byte, 4<<20)
	n, err := io.CopyBuffer(out, io.TeeReader(cancelled{ctx, in}, sum), buffer)
	if err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	// Read it back from the drive, not from memory.
	dropCache(out)
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		return err
	}
	again := sha256.New()
	if _, err := io.CopyBuffer(again, io.LimitReader(cancelled{ctx, out}, n), buffer); err != nil {
		return err
	}
	if !bytes.Equal(sum.Sum(nil), again.Sum(nil)) {
		return errors.New("the stick did not keep what was written; it may be worn out")
	}
	return nil
}

type cancelled struct {
	ctx context.Context
	io.Reader
}

func (c cancelled) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.Reader.Read(p)
}
