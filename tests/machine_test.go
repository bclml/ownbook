//go:build attacktest

package tests

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/machine"
	"github.com/bclml/yourbook/src/olddisks"
)

// pretendNAS has files for disks. Its copies "open" as an ordinary folder.
type pretendNAS struct {
	hold, inside string
	disks        []string
	usb          string // what the drive for the copy is called now
	trouble      string // a problem with opening one part

	mu        sync.Mutex
	erased    []string
	restarted bool
}

func (p *pretendNAS) Disks() ([]olddisks.Disk, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []olddisks.Disk{{Path: cmp.Or(p.usb, "usb"), Size: 1}}
	for _, path := range p.disks {
		d, err := olddisks.Describe(path)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

func (p *pretendNAS) Volumes() ([]machine.Volume, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return []machine.Volume{{ID: "v1", Name: "Big drive", Disk: cmp.Or(p.usb, "usb")}}, nil
}
func (p *pretendNAS) Hold(machine.Volume) (string, error) { return p.hold, nil }
func (p *pretendNAS) Shut() error                         { return nil }

func (p *pretendNAS) Open(images []string) ([]machine.Folder, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []machine.Folder{{Name: "volume1", Path: p.inside}}
	if p.trouble != "" {
		out = append(out, machine.Folder{Name: "volume2", Problem: p.trouble})
	}
	return out, nil
}

func (p *pretendNAS) Replace(disks []string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.erased = append(p.erased, disks...)
	return nil
}

func (p *pretendNAS) Restart() error { p.mu.Lock(); p.restarted = true; p.mu.Unlock(); return nil }

func (p *pretendNAS) set(edit func()) { p.mu.Lock(); edit(); p.mu.Unlock() }

// A NAS without a screen is set up from another computer, and its disks are
// only erased once everything on them is safe.
func TestNASBecomesABox(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	check(t, os.MkdirAll(in("disks"), 0o755))
	for _, name := range []string{"a", "b"} {
		check(t, os.WriteFile(in("disks/"+name), []byte(strings.Repeat(name, 5<<20)), 0o600))
	}
	// The chip the old system starts from: kept too, but never erased.
	write(t, in("disks"), "chip", strings.Repeat("c", 100<<10))
	write(t, in("old"), "Beach/one.jpg", photoWith("2018:07:04 12:30:00", 1, 300, 200))
	nas := &pretendNAS{hold: in("usb"), inside: in("old"), disks: []string{in("disks/a"), in("disks/b"), in("disks/chip")}, trouble: "unknown kind"}
	before := everythingIn(t, in("disks"))

	// The stick is prepared, and the code stays with its owner.
	code := must(homelink.Prepare(in("nas")))
	if _, err := homelink.Prepare(in("nas")); err == nil {
		t.Error("prepared twice")
	}
	l := must(net.Listen("tcp4", "127.0.0.1:0"))
	at := l.Addr().String()
	check(t, l.Close())
	m := must(machine.Start(in("nas"), nas))
	startMachine(t, in("nas"), at, m)
	// At home the computer finds the box by itself; here it is told where.
	var parts map[string]any
	check(t, json.Unmarshal(must(base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, "yourbook-home:"))), &parts))
	parts["addresses"] = []string{at}
	link := map[string]string{"code": "yourbook-home:" + base64.RawURLEncoding.EncodeToString(must(json.Marshal(parts)))}

	pc := startComputer(t, in("pc"), "127.0.0.1:0")
	check(t, pc.do("link", link, nil))
	if startComputer(t, in("thief"), "127.0.0.1:0").do("link", link, nil) == nil {
		t.Error("the first code worked twice")
	}
	check(t, pc.do("setup", map[string]string{"name": "Ana", "password": "ana's password"}, nil))
	status := func() (s machine.Status) { check(t, pc.read("machine", &s)); return s }
	replace := func() error { return pc.do("machine-replace", map[string]string{"words": machine.EraseWords}, nil) }

	if len(status().Disks) != 4 || replace() == nil {
		t.Error("wrong start")
	}
	check(t, pc.do("machine-keep", map[string]string{"volume": "v1"}, nil))
	until(t, "the copy", func() bool { s := status(); return s.Busy == "" && len(s.Inside) == 2 })
	if s := status(); len(s.Waiting) != 1 || !strings.Contains(s.Waiting[0], "volume2") || replace() == nil {
		t.Errorf("a part that can't be opened must stop it: %+v", s.Waiting)
	}
	nas.set(func() { nas.trouble = "" })
	check(t, pc.do("machine-keep", map[string]string{"volume": "v1"}, nil))
	until(t, "the copy again", func() bool { s := status(); return s.Busy == "" && len(s.Inside) == 1 })
	if s := status(); s.Waiting == nil || len(s.Waiting) != 0 { // the page breaks without a list
		t.Errorf("%#v", s.Waiting)
	}

	// The owner looks at the old files.
	check(t, pc.do("machine-show", map[string]string{"name": "volume1"}, nil))
	if pc.do("machine-show", map[string]string{"name": "../old"}, nil) == nil || pc.do("server-add", map[string]string{"folder": in("old")}, nil) == nil {
		t.Error("a linked computer could name a folder")
	}
	var shelf struct{ Items []struct{ Name string } }
	until(t, "the old photo", func() bool {
		return pc.read("library", &shelf) == nil && len(shelf.Items) == 1
	})
	if pc.do("machine-copy", map[string]string{"name": "volume1"}, nil) == nil {
		t.Error("copied into the box before it has storage")
	}

	// A roommate can't touch any of this.
	var joined struct{ Code string }
	check(t, pc.do("join-code", map[string]bool{"young": false}, &joined))
	var homeCode struct{ Code string }
	check(t, pc.do("home-code", struct{}{}, &homeCode))
	mate := startComputer(t, in("mate"), "127.0.0.1:0")
	check(t, mate.do("link", map[string]string{"code": homeCode.Code}, nil))
	check(t, mate.do("setup", map[string]string{"name": "Ben", "password": "ben's password", "join": joined.Code}, nil))
	for _, path := range []string{"machine-keep", "machine-replace", "machine-show", "machine-copy"} {
		if mate.do(path, map[string]string{"volume": "v1", "name": "volume1", "words": machine.EraseWords}, nil) == nil {
			t.Error("a roommate could use", path)
		}
	}

	// Adding a disk, or the wrong words, stops it.
	if pc.do("machine-replace", map[string]string{"words": "yes"}, nil) == nil {
		t.Error("the wrong words worked")
	}
	nas.set(func() { nas.disks = append(nas.disks, in("old/Beach/one.jpg")) })
	if replace() == nil {
		t.Error("a new disk went unnoticed")
	}
	nas.set(func() { nas.disks = nas.disks[:3] })
	nas.mu.Lock()
	if len(nas.erased) != 0 || everythingIn(t, in("disks")) != before {
		t.Error("the old disks changed too early")
	}
	nas.mu.Unlock()

	check(t, replace())
	until(t, "the restart", func() bool { nas.mu.Lock(); defer nas.mu.Unlock(); return nas.restarted })
	nas.mu.Lock()
	if !slices.Equal(nas.erased, nas.disks[:2]) {
		t.Errorf("erased %v", nas.erased)
	}
	nas.mu.Unlock()
	until(t, "the end", func() bool { return status().Finished })
	if replace() == nil {
		t.Error("erased twice")
	}
	check(t, pc.do("machine-copy", map[string]string{"name": "volume1"}, nil))
	until(t, "the old files in the box", func() bool {
		var v struct{ Versions []struct{ Source string } }
		return pc.read("versions", &v) == nil && len(v.Versions) == 1
	})
}

// Linux lists a machine's firmware with its disks. Nothing may ever write there.
func TestFirmwareIsNotADisk(t *testing.T) {
	for name, want := range map[string]bool{"sda": true, "nvme0n1": true, "mmcblk0": true, "vdb": true,
		"mtdblock0": false, "mmcblk0boot0": false, "mmcblk0rpmb": false, "ubiblock0_0": false, "sr0": false, "md0": false} {
		if olddisks.IsDisk(name) != want {
			t.Error(name)
		}
	}
}

// Disks can get other names at every start. The drive with the copy must then
// still be told apart from the old disks.
func TestDisksGetOtherNames(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	write(t, dir, "a", strings.Repeat("a", 5<<20))
	check(t, os.Mkdir(in("nas"), 0o700))
	nas := &pretendNAS{hold: in("usb"), inside: dir, disks: []string{in("a")}}
	m := must(machine.Start(in("nas"), nas))
	done := func() bool { s := m.Status(); return s.Busy == "" && len(s.Inside) == 1 && len(s.Waiting) == 0 }
	check(t, m.Keep("v1"))
	until(t, "the copy", done)
	nas.set(func() { nas.usb = "other" })
	if !done() {
		t.Error(m.Status().Waiting)
	}
	check(t, m.Close())
	m = must(machine.Start(in("nas"), nas))
	until(t, "the copy after a restart", done)
	check(t, m.Replace(machine.EraseWords))
	until(t, "the restart", func() bool { nas.mu.Lock(); defer nas.mu.Unlock(); return nas.restarted })
	if !slices.Equal(nas.erased, nas.disks) {
		t.Errorf("erased %v", nas.erased)
	}
	check(t, m.Close())
}
