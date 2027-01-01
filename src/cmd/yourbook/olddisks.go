package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bclml/yourbook/src/olddisks"
)

const oldDisksUsage = `Keep an exact copy of a machine's disks before changing its system (Linux).
Start the machine from another disk first, so that these are not in use.

  yourbook old-disks list                                    show the disks
  yourbook old-disks keep     -to DIR DISK...                copy disks, then check the copy
  yourbook old-disks ready    -from DIR DISK...              say whether everything is safely kept
  yourbook old-disks put-back -from DIR -number N -to DISK   make an old disk again

"keep" only reads the disks, and carries on where it stopped. The copies are
not encrypted. "put-back" erases the disk it writes to, and asks first.
`

func oldDisks(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(out, oldDisksUsage)
		return nil
	}
	flags := flag.NewFlagSet("old-disks "+args[0], flag.ContinueOnError)
	to := flags.String("to", "", "where to")
	from := flags.String("from", "", "folder with the copies")
	number := flags.Int("number", 0, "which copy")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	tell := reporter(out)
	switch args[0] {
	case "list":
		disks, err := olddisks.Disks()
		for _, d := range disks {
			fmt.Fprintf(out, "%-14s %7.1f GB  %s  %s\n", d.Path, float64(d.Size)/1e9, d.Model, d.Serial)
		}
		return err
	case "keep":
		if *to == "" {
			return errors.New("-to is required")
		}
		disks, err := chosenDisks(flags.Args())
		if err != nil {
			return err
		}
		if err := olddisks.Keep(ctx, *to, disks, tell); err != nil {
			return err
		}
		if err := olddisks.Check(ctx, *to, disks, tell); err != nil {
			return err
		}
		return ready(out, *to, disks)
	case "ready":
		if *from == "" {
			return errors.New("-from is required")
		}
		disks, err := chosenDisks(flags.Args())
		if err != nil {
			return err
		}
		return ready(out, *from, disks)
	case "put-back":
		if *from == "" || *to == "" {
			return errors.New("-from and -to are required")
		}
		if _, err := os.Stat(*to); err == nil {
			fmt.Fprintf(out, "Everything on %s will be erased. Type its name to go on: ", *to)
			typed, _ := bufio.NewReader(in).ReadString('\n')
			if strings.TrimSpace(typed) != *to {
				return errors.New("nothing was changed")
			}
		}
		if err := olddisks.PutBack(ctx, *from, *number, *to, tell); err != nil {
			return err
		}
		fmt.Fprintln(out, "The old disk is back, and was checked.")
		return nil
	}
	return fmt.Errorf("unknown command %q; run \"yourbook old-disks\"", args[0])
}

func ready(out io.Writer, folder string, disks []olddisks.Disk) error {
	reasons := olddisks.Ready(folder, disks)
	for _, r := range reasons {
		fmt.Fprintln(out, "  not safe yet:", r)
	}
	if len(reasons) > 0 {
		return errors.New("don't erase these disks")
	}
	fmt.Fprintln(out, "Everything on these disks is kept, and the copy was checked.")
	return nil
}

// chosenDisks describes the disks that were named, including image files.
func chosenDisks(paths []string) ([]olddisks.Disk, error) {
	if len(paths) == 0 {
		return nil, errors.New("name at least one disk")
	}
	known, _ := olddisks.Disks()
	var out []olddisks.Disk
next:
	for _, path := range paths {
		path, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		for _, d := range known {
			if d.Path == path {
				out = append(out, d)
				continue next
			}
		}
		d, err := olddisks.Describe(path)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

func reporter(out io.Writer) func(olddisks.Progress) {
	last := ""
	return func(p olddisks.Progress) {
		what := "writing"
		if p.Checking {
			what = "checking"
		}
		now := fmt.Sprintf("%s: %s %d%%", p.Disk, what, p.Done*100/p.Total)
		if now != last {
			last = now
			fmt.Fprintln(out, now)
		}
	}
}
