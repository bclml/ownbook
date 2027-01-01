package olddisks

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Check reads the old disks and their copies again, from start to end, and
// compares them. Only a copy that passes counts as kept.
func Check(ctx context.Context, folder string, disks []Disk, tell func(Progress)) error {
	list, err := List(folder)
	if err != nil {
		return err
	}
	var errs []error
	for _, d := range disks {
		n := find(list, d)
		if n < 0 {
			errs = append(errs, fmt.Errorf("%s has no copy", d.Path))
			continue
		}
		list[n].Checked = time.Time{}
		if err := save(folder, list); err != nil {
			return err
		}
		if err := checkOne(ctx, folder, list[n], d.Path, tell); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			errs = append(errs, fmt.Errorf("%s: %w", d.Path, err))
			continue
		}
		list[n].Checked = time.Now().UTC()
		if err := save(folder, list); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}

func checkOne(ctx context.Context, folder string, k Kept, path string, tell func(Progress)) (err error) {
	old, length, err := openOld(path)
	if err != nil {
		return err
	}
	defer old.Close()
	if length != k.Size {
		return errors.New("the disk is not the size it was")
	}
	image, pieces, err := openCopy(folder, k)
	if err != nil {
		return err
	}
	defer image.Close()
	// Read from the disks themselves, not from what memory still holds.
	forget(old)
	forget(image)
	buf := make([]byte, pieceSize)
	for piece, want := range pieces {
		if err := ctx.Err(); err != nil {
			return err
		}
		at := int64(piece) * pieceSize
		data := part(buf, k.Size, piece)
		if _, err := image.ReadAt(data, at); err != nil {
			return fmt.Errorf("the copy can't be read: %w", err)
		}
		if sha256.Sum256(data) != want {
			return errors.New("the copy is damaged; make a new one in another folder")
		}
		// Parts that couldn't be read before may come out differently now.
		// Ready reports those separately.
		readAll(old, data, at)
		for _, bad := range k.Unreadable {
			from, to := max(bad.At, at), min(bad.At+bad.Length, at+int64(len(data)))
			if from < to {
				clear(data[from-at : to-at])
			}
		}
		if sha256.Sum256(data) != want {
			return errors.New("the old disk no longer matches its copy, so something changed it or it is failing")
		}
		if tell != nil {
			tell(Progress{Disk: path, Checking: true, Done: at + int64(len(data)), Total: k.Size})
		}
	}
	return nil
}

func openCopy(folder string, k Kept) (*os.File, [][sha256.Size]byte, error) {
	pieces, err := readPieces(folder, k)
	if err != nil {
		return nil, nil, err
	}
	if int64(len(pieces)) != (k.Size+pieceSize-1)/pieceSize {
		return nil, nil, errors.New("the copy is not finished")
	}
	image, err := os.Open(filepath.Join(folder, k.File))
	if err != nil {
		return nil, nil, err
	}
	if info, err := image.Stat(); err != nil || info.Size() != k.Size {
		return nil, nil, errors.Join(errors.New("the copy is not complete"), err, image.Close())
	}
	return image, pieces, nil
}

// Ready gives every reason why the old disks may not be erased yet. Nothing
// may be erased unless it returns nothing.
func Ready(folder string, disks []Disk) []string {
	list, err := List(folder)
	if err != nil {
		return []string{err.Error()}
	}
	if len(disks) == 0 {
		return []string{"no old disks were found"}
	}
	var reasons []string
	for _, d := range disks {
		n := find(list, d)
		if n < 0 {
			reasons = append(reasons, d.Path+" has no copy")
			continue
		}
		if k := list[n]; len(k.Unreadable) > 0 {
			reasons = append(reasons, fmt.Sprintf("%s has %d part(s) that can't be read, so its copy is not complete", d.Path, len(k.Unreadable)))
		} else if k.Checked.IsZero() {
			reasons = append(reasons, "the copy of "+d.Path+" has not been checked")
		}
		image, _, err := openCopy(folder, list[n])
		if err != nil {
			reasons = append(reasons, d.Path+": "+err.Error())
			continue
		}
		image.Close()
	}
	return reasons
}

// PutBack writes copy number n (starting at 1) onto a disk, erasing what that
// disk holds, or into a new file. It then reads everything back to check it.
func PutBack(ctx context.Context, folder string, n int, to string, tell func(Progress)) (err error) {
	list, err := List(folder)
	if err != nil {
		return err
	}
	if n < 1 || n > len(list) {
		return fmt.Errorf("there is no copy number %d", n)
	}
	k := list[n-1]
	image, pieces, err := openCopy(folder, k)
	if err != nil {
		return err
	}
	defer image.Close()
	// Find damage in the copy before anything on the target is erased.
	buf := make([]byte, pieceSize)
	pass := func(checking bool, from io.ReaderAt, each func([]byte, int64) error) error {
		for piece, want := range pieces {
			if err := ctx.Err(); err != nil {
				return err
			}
			at := int64(piece) * pieceSize
			data := part(buf, k.Size, piece)
			if _, err := from.ReadAt(data, at); err != nil {
				return err
			}
			if sha256.Sum256(data) != want {
				return errors.New("does not match what the old disk held")
			}
			if each != nil {
				if err := each(data, at); err != nil {
					return err
				}
			}
			if tell != nil {
				tell(Progress{Disk: to, Checking: checking, Done: at + int64(len(data)), Total: k.Size})
			}
		}
		return nil
	}
	if err := pass(true, image, nil); err != nil {
		return fmt.Errorf("the copy: %w", err)
	}
	out, err := openTarget(to, k.Size)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	if err := pass(false, image, func(data []byte, at int64) error {
		_, err := out.WriteAt(data, at)
		return err
	}); err != nil {
		return fmt.Errorf("putting the old disk back stopped: %w", err)
	}
	if err := out.Sync(); err != nil {
		return err
	}
	forget(out)
	if err := pass(true, out, nil); err != nil {
		return fmt.Errorf("the disk that was written: %w", err)
	}
	return nil
}
