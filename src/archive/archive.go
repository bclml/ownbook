// Package archive brings in the files that sites such as Google, Facebook and
// TikTok let their users download. Everything in an archive is kept. Dates,
// descriptions and albums that a site put in separate files are joined back to
// the photos and videos they belong to.
package archive

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/media"
)

const (
	maxProblems = 100
	maxNotes    = 64 << 20 // the largest description file that is read
)

// Report tells people what came in, so they know before closing an account.
type Report struct {
	Site      string             `json:"site"`
	Finished  time.Time          `json:"finished"`
	Counts    map[media.Kind]int `json:"counts"`
	Files     int                `json:"files"`
	New       int                `json:"new"` // the rest was already here
	Problems  []string           `json:"problems"`
	MoreCount int                `json:"more"` // problems beyond those listed
}

type entry struct {
	name     string // cleaned, with forward slashes
	size     int64
	modified time.Time
	open     func() (io.ReadCloser, error)
}

type reading struct {
	entries []entry
	byName  map[string]int
	byEnd   map[string]string // full names, by how they end
	report  Report
	close   []func() error
}

func (r *reading) problem(name string, err error) {
	if len(r.report.Problems) >= maxProblems {
		r.report.MoreCount++
		return
	}
	r.report.Problems = append(r.report.Problems, name+": "+err.Error())
}

// Read brings in an archive. Large ones come in several zip files, which must
// be given together. An unpacked folder works too.
func Read(ctx context.Context, paths []string, to backup.Pieces) (backup.Snapshot, Report, error) {
	r := &reading{byName: map[string]int{}, report: Report{Counts: map[media.Kind]int{}, Problems: []string{}}}
	defer func() {
		for _, c := range r.close {
			c()
		}
	}()
	fail := func(err error) (backup.Snapshot, Report, error) { return backup.Snapshot{}, r.report, err }
	if len(paths) == 0 {
		return fail(errors.New("choose an archive first"))
	}
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			return fail(fmt.Errorf("%q must be a full path", p))
		}
		if err := r.add(p); err != nil {
			return fail(fmt.Errorf("%s: %w", filepath.Base(p), err))
		}
	}
	if len(r.entries) == 0 {
		return fail(errors.New("there are no files in it"))
	}
	r.report.Site = r.site(paths)
	about := r.describe(ctx)
	snap := backup.Snapshot{Source: filepath.Base(paths[0]), Import: r.report.Site, Files: []backup.File{}}
	for _, e := range r.entries {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		f := backup.File{Path: e.name, Size: e.size, Modified: e.modified.UTC()}
		if known, ok := about[e.name]; ok {
			f.Taken = known.taken
			if !known.empty() {
				f.About = &known.About
			}
		}
		if f.Taken.IsZero() {
			f.Taken = dateInName(r.report.Site, e.name)
		}
		fresh, err := fill(ctx, &f, e, to)
		if backup.IsStoreError(err) {
			return fail(err)
		}
		if err != nil {
			r.problem(e.name, err)
			continue
		}
		snap.Files = append(snap.Files, f)
		if Hidden(f.Path) {
			continue
		}
		r.report.Files++
		r.report.Counts[media.KindOf(f.Path)]++
		if fresh {
			r.report.New++
		}
	}
	if len(snap.Files) == 0 {
		return fail(errors.New("none of its files could be read"))
	}
	for _, p := range r.report.Problems {
		snap.Problems = append(snap.Problems, backup.Problem{Path: "", Reason: p})
	}
	r.report.Finished = time.Now().UTC()
	return snap, r.report, nil
}

func fill(ctx context.Context, f *backup.File, e entry, to backup.Pieces) (bool, error) {
	in, err := e.open()
	if err != nil {
		return false, err
	}
	defer in.Close()
	return backup.Fill(ctx, f, in, to)
}

// Hidden spots the files an archive uses to describe the others. They are kept,
// but are not shown between someone's photos and documents.
func Hidden(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".json", ".html", ".htm", ".js", ".css":
		return true
	}
	return strings.HasPrefix(path.Base(name), ".")
}

func (r *reading) add(p string) error {
	info, err := os.Stat(p)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return r.addZip(p)
	}
	parts, err := filepath.Glob(filepath.Join(globSafe(p), "*.zip"))
	if err != nil {
		return err
	}
	if len(parts) > 0 {
		for _, part := range parts {
			if err := r.addZip(part); err != nil {
				return fmt.Errorf("%s: %w", filepath.Base(part), err)
			}
		}
		return nil
	}
	return r.addFolder(p)
}

// globSafe keeps brackets in a folder's name from being read as a pattern.
func globSafe(p string) string {
	if os.PathSeparator == '\\' {
		return strings.ReplaceAll(p, "[", "[[]")
	}
	return strings.NewReplacer("\\", "\\\\", "[", "\\[", "*", "\\*", "?", "\\?").Replace(p)
}

func (r *reading) addZip(p string) error {
	z, err := zip.OpenReader(p)
	if errors.Is(err, zip.ErrFormat) {
		return errors.New("this is not a zip file, or the download was not finished")
	}
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return err
	}
	r.close = append(r.close, z.Close)
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		e := entry{name: f.Name, size: int64(f.UncompressedSize64), modified: f.Modified, open: f.Open}
		if f.Flags&1 != 0 {
			r.problem(f.Name, errors.New("locked with a password"))
			continue
		}
		if e.size < 0 {
			r.problem(f.Name, errors.New("damaged"))
			continue
		}
		r.put(e)
	}
	return nil
}

func (r *reading) addFolder(root string) error {
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if p == root {
			return err
		}
		rel, relErr := filepath.Rel(root, p)
		if relErr != nil {
			return relErr
		}
		if err != nil {
			r.problem(rel, err)
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			r.problem(rel, err)
			return nil
		}
		r.put(entry{filepath.ToSlash(rel), info.Size(), info.ModTime(), func() (io.ReadCloser, error) { return os.Open(p) }})
		return nil
	})
}

// put cleans a name and adds the file. Names in a zip can't be trusted.
func (r *reading) put(e entry) {
	name := strings.ToValidUTF8(strings.ReplaceAll(e.name, "\\", "/"), "_")
	name = strings.Map(func(c rune) rune {
		if c < ' ' || strings.ContainsRune(`<>:"|?*`, c) { // not allowed on Windows
			return '_'
		}
		return c
	}, name)
	name = path.Clean(name)
	if !filepath.IsLocal(filepath.FromSlash(name)) || name == "." {
		r.problem(e.name, errors.New("its name leads outside the archive"))
		return
	}
	// Every part of a large archive can hold its own file with the same name.
	ext := path.Ext(name)
	for n, first := 2, strings.TrimSuffix(name, ext); ; n++ {
		if _, taken := r.byName[name]; !taken {
			break
		}
		name = fmt.Sprintf("%s (%d)%s", first, n, ext)
	}
	e.name = name
	r.byName[name] = len(r.entries)
	r.entries = append(r.entries, e)
}

// site recognizes who made an archive.
func (r *reading) site(paths []string) string {
	has := func(parts ...string) bool {
		return slices.ContainsFunc(r.entries, func(e entry) bool {
			return slices.ContainsFunc(parts, func(p string) bool { return strings.Contains("/"+strings.ToLower(e.name), p) })
		})
	}
	named := func(word string) bool { return strings.HasPrefix(strings.ToLower(filepath.Base(paths[0])), word) }
	switch {
	case has("/your_instagram_activity/") || named("instagram-"):
		return "Instagram"
	case has("/your_facebook_activity/") || named("facebook-"):
		return "Facebook"
	case has("/takeout/") || named("takeout-"):
		return "Google"
	case has("/user_data_tiktok.json", "/user_data.json") || named("tiktok"):
		return "TikTok"
	case has("/data/tweets.js", "/data/tweet.js", "/data/tweets_media/"):
		return "X"
	case has("/saved_posts.csv", "/post_votes.csv", "/subscribed_subreddits.csv"):
		return "Reddit"
	}
	return "Archive"
}
