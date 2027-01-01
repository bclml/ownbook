// Package olddisks keeps an exact copy of the disks a machine had before
// YourBook, so that turning a NAS into a box never loses anything.
//
// It copies whole disks, byte for byte, instead of files. That way it also
// keeps what YourBook doesn't understand: earlier versions, backups of other
// computers, user accounts, settings, encrypted folders, disks joined in a
// RAID, and the old system itself. PutBack makes the old disks again.
//
// The rules, for anyone changing this:
//
//   - Old disks are only ever opened for reading, except by PutBack.
//   - Nothing here erases a disk. Code that does must first call Ready, and
//     must stop if it returns anything at all.
//   - A piece counts as copied only after it is safely on the other disk, so
//     a power cut at any moment loses a little time and nothing else.
//   - Anything that couldn't be read is written down and reported, never
//     skipped in silence.
//
// The copies are plain disk images (not encrypted), so that common tools can
// read them even if YourBook is gone.
package olddisks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/store"
)

const (
	pieceSize = 4 << 20
	// syncEvery is how many pieces are copied between making sure they are
	// safely on the disk.
	syncEvery = 32
	listName  = "old-disks.json"
	spare     = 1 << 30 // room to leave on the disk that gets the copy
)

// Disk is one whole disk.
type Disk struct {
	Path   string `json:"path"` // such as /dev/sda; can differ after a restart
	Model  string `json:"model,omitempty"`
	Serial string `json:"serial,omitempty"`
	Size   int64  `json:"size"`
	// Removable is what the disk says about itself, and only a hint.
	Removable bool `json:"removable,omitempty"`
}

// IsDisk tells a real disk from the other things Linux lists with them, by its
// name: what it builds itself on top of disks, CD drives, and the chips that
// hold the machine's own firmware. Writing to such a chip could ruin it.
func IsDisk(name string) bool {
	for _, kind := range []string{"loop", "ram", "zram", "dm-", "md", "sr", "fd", "nbd", "mtd", "ubi", "pmem"} {
		if strings.HasPrefix(name, kind) {
			return false
		}
	}
	return !strings.HasPrefix(name, "mmcblk") || !strings.Contains(name, "boot") && !strings.Contains(name, "rpmb")
}

// Storage chooses the disks that are worth using together. The little drive that
// an old NAS starts from is not: a mirror is only as large as its smallest disk.
// It is copied like the others, and stays as it is.
func Storage(disks []Disk) (out []Disk) {
	var largest int64
	for _, d := range disks {
		largest = max(largest, d.Size)
	}
	for _, d := range disks {
		if d.Size >= largest/8 {
			out = append(out, d)
		}
	}
	return out
}

// Same reports whether two descriptions are of the same disk.
func (d Disk) Same(other Disk) bool {
	if d.Size != other.Size || d.Model != other.Model || d.Serial != other.Serial {
		return false
	}
	return d.Serial != "" || d.Path == other.Path
}

// Kept is the copy of one disk.
type Kept struct {
	Disk
	File string `json:"file"`
	// Unreadable lists the parts of the old disk that couldn't be read, in
	// bytes from its start. They are zeros in the copy.
	Unreadable []Part `json:"unreadable,omitempty"`
	// Checked is when the whole copy was last found equal to the old disk.
	Checked time.Time `json:"checked,omitzero"`
}

// Part is a stretch of a disk.
type Part struct {
	At     int64 `json:"at"`
	Length int64 `json:"length"`
}

// Progress is reported after every piece.
type Progress struct {
	Disk        string
	Checking    bool
	Done, Total int64
}

// List reads what a folder of copies holds. A folder without copies gives an
// empty list.
func List(folder string) ([]Kept, error) {
	data, err := os.ReadFile(filepath.Join(folder, listName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Kept
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("the list of old disks is damaged: %w", err)
	}
	for n, k := range list {
		if k.File != fileName(n) || k.Size <= 0 {
			return nil, errors.New("the list of old disks is damaged")
		}
	}
	return list, nil
}

func save(folder string, list []Kept) error {
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return store.Replace(filepath.Join(folder, listName), data)
}

func fileName(n int) string { return fmt.Sprintf("old-disk-%d.img", n+1) }

// Keep copies disks into a folder on another disk. Running it again carries
// on where it stopped. The copies still have to be checked with Check.
func Keep(ctx context.Context, folder string, disks []Disk, tell func(Progress)) error {
	if len(disks) == 0 {
		return errors.New("choose at least one disk")
	}
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	list, err := List(folder)
	if err != nil {
		return err
	}
	// Open every disk first: one that is in use stops everything before any
	// work is done. That includes the disk the copy is going to, which is in
	// use because the folder is on it.
	type job struct {
		n  int
		in *os.File
	}
	var jobs []job
	defer func() {
		for _, j := range jobs {
			j.in.Close()
		}
	}()
	var need int64
	for _, d := range disks {
		in, size, err := openOld(d.Path)
		if err != nil {
			return err
		}
		if size != d.Size {
			return errors.Join(fmt.Errorf("%s is not the size it was; look at the disks again", d.Path), in.Close())
		}
		n := find(list, d)
		if n < 0 {
			n = len(list)
			list = append(list, Kept{Disk: d, File: fileName(n)})
		}
		list[n].Path = d.Path
		jobs = append(jobs, job{n, in})
		done, err := readPieces(folder, list[n])
		if err != nil {
			return err
		}
		need += d.Size - min(d.Size, int64(len(done))*pieceSize)
	}
	free, err := freeSpace(folder)
	if err != nil {
		return err
	}
	if need > 0 && free < need+spare {
		return fmt.Errorf("not enough room: the copy can need %s, and only %s is free", size(need+spare), size(free))
	}
	if err := store.Replace(filepath.Join(folder, "READ ME.txt"), []byte(readMe)); err != nil {
		return err
	}
	if err := save(folder, list); err != nil {
		return err
	}
	for _, j := range jobs {
		if err := copyDisk(ctx, folder, list, j.n, j.in, tell); err != nil {
			return fmt.Errorf("%s: %w", list[j.n].Path, err)
		}
	}
	return nil
}

func find(list []Kept, d Disk) int {
	for n, k := range list {
		if k.Disk.Same(d) {
			return n
		}
	}
	return -1
}

func copyDisk(ctx context.Context, folder string, list []Kept, n int, in io.ReaderAt, tell func(Progress)) (err error) {
	kept := &list[n]
	done, err := readPieces(folder, *kept)
	if err != nil {
		return err
	}
	buf := make([]byte, pieceSize)
	// Serial numbers can be missing or shared, so also look at the content
	// before adding to a copy that was started earlier.
	if len(done) > 0 {
		for _, piece := range []int{0, len(done) - 1} {
			data := part(buf, kept.Size, piece)
			if len(readAll(in, data, int64(piece)*pieceSize)) == 0 && sha256.Sum256(data) != done[piece] {
				return errors.New("this disk has changed since its copy was started; keep it in a new folder")
			}
		}
	}
	if int64(len(done))*pieceSize >= kept.Size {
		return nil
	}
	out, err := os.OpenFile(filepath.Join(folder, kept.File), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	if err := out.Truncate(kept.Size); err != nil {
		return fmt.Errorf("make room for the copy (the drive may not allow files this large): %w", err)
	}
	pieces, err := os.OpenFile(filepath.Join(folder, kept.File+".pieces"), os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, pieces.Close()) }()
	// A power cut can leave part of an entry at the end.
	if err := pieces.Truncate(int64(len(done)) * sha256.Size); err != nil {
		return err
	}
	kept.Checked = time.Time{}
	var fresh []byte
	old := make([]byte, pieceSize)
	settle := func(next int) error {
		// The order matters: the data, then what couldn't be read, then the
		// note that these pieces are done.
		if err := errors.Join(out.Sync(), save(folder, list)); err != nil {
			return err
		}
		if _, err := pieces.WriteAt(fresh, int64(next)*sha256.Size-int64(len(fresh))); err != nil {
			return err
		}
		fresh = fresh[:0]
		return pieces.Sync()
	}
	// Forget unreadable parts after the last finished piece; they come again.
	start := int64(len(done)) * pieceSize
	for k := len(kept.Unreadable); k > 0 && kept.Unreadable[k-1].At >= start; k-- {
		kept.Unreadable = kept.Unreadable[:k-1]
	}
	for piece := len(done); int64(piece)*pieceSize < kept.Size; piece++ {
		if err := ctx.Err(); err != nil {
			return errors.Join(err, settle(piece))
		}
		at := int64(piece) * pieceSize
		data := part(buf, kept.Size, piece)
		kept.Unreadable = append(kept.Unreadable, readAll(in, data, at)...)
		// Empty space is left out of the file where the drive allows it,
		// unless an interrupted run left something there.
		write := !empty(data)
		if !write {
			was := part(old, kept.Size, piece)
			if _, err := out.ReadAt(was, at); err != nil {
				return err
			}
			write = !empty(was)
		}
		if write {
			if _, err := out.WriteAt(data, at); err != nil {
				return errors.Join(err, settleBefore(settle, fresh, piece))
			}
		}
		sum := sha256.Sum256(data)
		fresh = append(fresh, sum[:]...)
		last := at+int64(len(data)) >= kept.Size
		if last || len(fresh) >= syncEvery*sha256.Size {
			if err := settle(piece + 1); err != nil {
				return err
			}
		}
		if tell != nil {
			tell(Progress{Disk: kept.Path, Done: at + int64(len(data)), Total: kept.Size})
		}
	}
	return nil
}

func settleBefore(settle func(int) error, fresh []byte, piece int) error {
	if len(fresh) == 0 {
		return nil
	}
	return settle(piece)
}

// readPieces returns the checksums of the pieces copied so far.
func readPieces(folder string, k Kept) ([][sha256.Size]byte, error) {
	data, err := os.ReadFile(filepath.Join(folder, k.File+".pieces"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([][sha256.Size]byte, len(data)/sha256.Size)
	for n := range out {
		copy(out[n][:], data[n*sha256.Size:])
	}
	if int64(len(out)) > (k.Size+pieceSize-1)/pieceSize {
		return nil, errors.New("the list of copied pieces is damaged")
	}
	return out, nil
}

func part(buf []byte, size int64, piece int) []byte {
	return buf[:min(pieceSize, size-int64(piece)*pieceSize)]
}

// readAll fills data. Where that fails it tries again in small steps, leaves
// zeros for what can't be read, and returns those parts.
func readAll(in io.ReaderAt, data []byte, at int64) []Part {
	if n, err := in.ReadAt(data, at); n == len(data) || err == nil {
		return nil
	}
	const step = 4096
	var bad []Part
	for from := 0; from < len(data); from += step {
		small := data[from:min(from+step, len(data))]
		if n, _ := in.ReadAt(small, at+int64(from)); n == len(small) {
			continue
		}
		clear(small)
		here := at + int64(from)
		if k := len(bad) - 1; k >= 0 && bad[k].At+bad[k].Length == here {
			bad[k].Length += int64(len(small))
		} else {
			bad = append(bad, Part{At: here, Length: int64(len(small))})
		}
	}
	return bad
}

var zeros [pieceSize]byte

func empty(data []byte) bool { return bytes.Equal(data, zeros[:len(data)]) }

func size(n int64) string {
	if n >= 1<<40 {
		return fmt.Sprintf("%.1f TB", float64(n)/(1<<40))
	}
	return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
}

const readMe = `These are exact copies of the disks this machine had before YourBook.

Don't delete them until you are sure that you need nothing from before.
They are not encrypted: anyone who has this drive can read them.

To put a disk back with YourBook (this erases the disk you put it on):

    yourbook old-disks put-back -from THIS-FOLDER -number 1 -to DISK

Without YourBook, each old-disk-N.img is a plain disk image. On Linux, "dd"
writes it to a disk of the same size or larger. old-disks.json says which
disk each image came from.
`
