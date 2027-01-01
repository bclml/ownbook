// Package update finds and installs new versions of YourBook.
//
// Every release has a small list of its files, signed with the project's
// release key. Nothing is installed unless the signature is right and the file
// is exactly the one in the list. Checking sends nothing about this computer
// except what any download does: its internet address.
package update

import (
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/store"
)

// Version is this program's own. Releases set it while building.
var Version = "0.0.0"

// releaseKey is the public half of the key that signs releases. The other half
// is in the project's secrets. Whoever builds their own YourBook makes their own
// with "yourbook release-key"; without one nothing can be installed.
var releaseKey = "HYW8v6ovVW8kWFoPFib8/A3E4q/Uq9GlqNqGkSA2AoQ="

const (
	releases  = "https://github.com/bclml/yourbook/releases/"
	latest    = "latest/download/"
	listName  = "yourbook-release.json"
	stateFile = "update.json"
	every     = 24 * time.Hour
	maxList   = 1 << 20
	label     = "ownbook release\x00"
)

// File is one download of a release.
type File struct {
	For    string `json:"for"`    // such as "program/windows/amd64"
	Name   string `json:"name"`   // ends in .gz
	Size   int64  `json:"size"`   // unpacked
	SHA256 string `json:"sha256"` // unpacked
}

// Release is a signed list.
type Release struct {
	Version string    `json:"version"`
	Date    time.Time `json:"date"`
	Notes   string    `json:"notes"`
	Files   []File    `json:"files"`
}

type sealed struct {
	Release []byte `json:"release"` // as JSON, exactly as it was signed
	Sign    []byte `json:"sign"`
}

// Seal signs a release.
func Seal(key ed25519.PrivateKey, r Release) ([]byte, error) {
	if !versionShape.MatchString(r.Version) {
		return nil, errors.New("a version looks like 1.2.3")
	}
	return Sign(key, label, r)
}

// Sign signs any list of the project. The label says what for.
func Sign(key ed25519.PrivateKey, label string, v any) ([]byte, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.Marshal(sealed{data, ed25519.Sign(key, append([]byte(label), data...))})
}

// Signed reads a list, if the project really signed it.
func Signed(label string, data []byte, out any) error {
	key, err := base64.StdEncoding.DecodeString(releaseKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return ErrNoKey
	}
	var s sealed
	if err := json.Unmarshal(data, &s); err != nil || !ed25519.Verify(key, append([]byte(label), s.Release...), s.Sign) {
		return errors.New("that list is not signed by the YourBook project")
	}
	return json.Unmarshal(s.Release, out)
}

// Small downloads one of the project's lists.
func Small(ctx context.Context, name string) ([]byte, error) {
	if releaseKey == "" {
		return nil, ErrNoKey
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	body, err := fetch(ctx, latest+name)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return io.ReadAll(io.LimitReader(body, maxList))
}

// NewKey makes a release key. The private half belongs in the project's secrets.
func NewKey() (public, private string, err error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	return base64.StdEncoding.EncodeToString(pub), base64.StdEncoding.EncodeToString(key.Seed()), err
}

// Key reads the private half.
func Key(text string) (ed25519.PrivateKey, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("that is not a release key")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func open(data []byte) (Release, error) {
	var r Release
	if err := Signed(label, data, &r); err != nil {
		return Release{}, err
	}
	if !versionShape.MatchString(r.Version) {
		return Release{}, errors.New("the list of new versions can't be read")
	}
	return r, nil
}

// ReadList reads a signed list from a file.
func ReadList(path string) (Release, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Release{}, err
	}
	return open(data)
}

// ErrNoKey means that this build can't check releases.
var ErrNoKey = errors.New("this version of YourBook can't update itself; download new versions from its page on GitHub")

var versionShape = regexp.MustCompile(`^\d{1,5}\.\d{1,5}\.\d{1,5}$`)

// Newer compares two versions.
func Newer(a, b string) bool {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(x), len(y)) {
		n, _ := strconv.Atoi(x[i])
		m, _ := strconv.Atoi(y[i])
		if n != m {
			return n > m
		}
	}
	return false
}

// Status is what the person sees.
type Status struct {
	Version string    `json:"version"`
	Can     bool      `json:"can"`   // this build can update itself
	Off     bool      `json:"off"`   // don't look by itself
	Night   bool      `json:"night"` // put new versions in place by itself, at night
	Skip    string    `json:"skip,omitempty"`
	Looked  time.Time `json:"looked,omitzero"`
	New     *Release  `json:"new,omitempty"`
	Busy    string    `json:"busy,omitempty"`
	Done    float64   `json:"done,omitempty"`  // part of the download
	Ready   string    `json:"ready,omitempty"` // version that starts next time
	Problem string    `json:"problem,omitempty"`
}

type state struct {
	Off    bool            `json:"off,omitempty"`
	Night  bool            `json:"night,omitempty"`
	Skip   string          `json:"skip,omitempty"`
	Looked time.Time       `json:"looked,omitzero"`
	List   json.RawMessage `json:"list,omitempty"` // signed, so it is checked again
}

// Updater looks for new versions and installs them.
type Updater struct {
	file, dir string
	install   func(ctx context.Context, path string, version string) error
	kind      string

	mu    sync.Mutex
	state state
	now   Status
}

// New keeps its notes and downloads in dir. Kind and install say what is
// replaced: the program, or the whole system of a box.
func New(dir, kind string, install func(ctx context.Context, path, version string) error) *Updater {
	u := &Updater{file: filepath.Join(dir, stateFile), dir: filepath.Join(dir, "downloads"), kind: kind, install: install}
	if data, err := os.ReadFile(u.file); err == nil {
		_ = json.Unmarshal(data, &u.state) // unreadable notes only mean looking again
	}
	return u
}

// Program is the kind for the program on this computer.
func Program() string { return "program/" + runtime.GOOS + "/" + runtime.GOARCH }

// Run looks once a day, until ctx ends.
func (u *Updater) Run(ctx context.Context) {
	for {
		u.mu.Lock()
		due := !u.state.Off && releaseKey != "" && time.Since(u.state.Looked) > every
		u.mu.Unlock()
		if due {
			_ = u.Look(ctx) // offline is fine; the page shows when it last worked
		}
		if s := u.Status(); s.Can && s.Night && !s.Off && s.New != nil && s.New.Version != s.Skip && s.Ready != s.New.Version && s.Problem == "" && quiet(time.Now()) {
			_ = u.Install(ctx) // the page says how it went
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}

// quiet is when nobody minds a busy computer. The new version still waits for
// a restart, because everyone has to sign in again after one.
func quiet(t time.Time) bool { return t.Hour() >= 1 && t.Hour() < 6 }

func (u *Updater) save() error { // the caller holds mu
	data, err := json.Marshal(u.state)
	if err != nil {
		return err
	}
	return store.Replace(u.file, data)
}

func fetch(ctx context.Context, name string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releases+name, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "YourBook")
	client := http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" || len(via) > 5 {
			return errors.New("bad redirect")
		}
		return nil
	}}
	res, err := client.Do(req)
	if err != nil {
		return nil, errors.New("the page with new versions can't be reached")
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, errors.New("there is no such download yet")
	}
	return res.Body, nil
}

// Look asks for the newest version now.
func (u *Updater) Look(ctx context.Context) error {
	data, err := Small(ctx, listName)
	if err != nil {
		return err
	}
	if _, err := open(data); err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.state.Looked, u.state.List = time.Now().UTC(), data
	if u.now.Busy == "" {
		u.now.Problem = "" // so that a night that went wrong is tried again
	}
	return u.save()
}

// Latest is the newest release this computer knows of.
func (u *Updater) Latest() (Release, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.state.List) == 0 {
		return Release{}, errors.New("look for new versions first")
	}
	return open(u.state.List)
}

// Status describes how it stands.
func (u *Updater) Status() Status {
	r, err := u.Latest()
	u.mu.Lock()
	defer u.mu.Unlock()
	out := u.now
	out.Version, out.Can, out.Off, out.Skip, out.Looked, out.Night = Version, releaseKey != "" && u.install != nil, u.state.Off, u.state.Skip, u.state.Looked, u.state.Night
	if err == nil && Newer(r.Version, Version) {
		r.Files = nil
		out.New = &r
	}
	return out
}

// Set changes whether it looks and installs by itself, and a version to leave
// out.
func (u *Updater) Set(off bool, skip string, night bool) error {
	if skip != "" && !versionShape.MatchString(skip) {
		return errors.New("that is not a version")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.state.Off, u.state.Skip, u.state.Night = off, skip, night
	return u.save()
}

// Install downloads the newest version and puts it in place. It is used from
// the next start.
//
// It looks again first. The list can be a day old, and there may be a newer
// version by now.
func (u *Updater) Install(ctx context.Context) error {
	if u.install != nil {
		_ = u.Look(ctx) // what is already downloaded works without internet
	}
	r, err := u.Latest()
	if err != nil {
		return err
	}
	if u.install == nil {
		return ErrNoKey
	}
	if !Newer(r.Version, Version) {
		return errors.New("this is the newest version")
	}
	u.mu.Lock()
	if u.now.Busy != "" {
		u.mu.Unlock()
		return errors.New("already busy")
	}
	u.now = Status{Busy: "downloading"}
	u.mu.Unlock()
	tell := func(part float64) {
		u.mu.Lock()
		u.now.Done = part
		u.mu.Unlock()
	}
	path, err := u.Get(ctx, r, u.kind, tell)
	if err == nil {
		u.mu.Lock()
		u.now.Busy = "installing"
		u.mu.Unlock()
		err = u.install(ctx, path, r.Version)
		err = errors.Join(err, os.Remove(path))
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.now = Status{Ready: r.Version}
	if err != nil {
		u.now = Status{Problem: err.Error()}
	}
	return err
}

// Get downloads one file of a release, unpacks it and checks it. One that is
// already here is used again, so that it also works without internet.
func (u *Updater) Get(ctx context.Context, r Release, kind string, tell func(float64)) (string, error) {
	n := slices.IndexFunc(r.Files, func(f File) bool { return f.For == kind })
	if n < 0 {
		return "", errors.New("there is no download for this kind of computer yet")
	}
	f := r.Files[n]
	if f.Name != filepath.Base(f.Name) || !filepath.IsLocal(f.Name) || f.Size <= 0 {
		return "", errors.New("the list of new versions can't be read")
	}
	path := filepath.Join(u.dir, r.Version+"-"+strings.TrimSuffix(f.Name, ".gz"))
	if sum, err := hashOf(path); err == nil && sum == f.SHA256 {
		return path, nil
	}
	if err := os.MkdirAll(u.dir, 0o700); err != nil {
		return "", err
	}
	// From the release that the list belongs to. The latest one has files with
	// the same names, which would look damaged.
	body, err := fetch(ctx, "download/v"+r.Version+"/"+f.Name)
	if err != nil {
		return "", err
	}
	defer body.Close()
	in, err := gzip.NewReader(body)
	if err != nil {
		return "", err
	}
	out, err := os.OpenFile(path+".part", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o700)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	// One more byte than expected is enough to know it is wrong.
	_, err = io.Copy(io.MultiWriter(out, sum, &meter{total: f.Size, tell: tell}), io.LimitReader(in, f.Size+1))
	err = errors.Join(err, out.Sync(), out.Close())
	if err == nil && hex.EncodeToString(sum.Sum(nil)) != f.SHA256 {
		err = errors.New("the download is damaged, or is not the real one")
	}
	if err != nil {
		return "", errors.Join(err, os.Remove(path+".part"))
	}
	return path, os.Rename(path+".part", path)
}

type meter struct {
	done, total int64
	tell        func(float64)
}

func (m *meter) Write(p []byte) (int, error) {
	m.done += int64(len(p))
	m.tell(min(1, float64(m.done)/float64(m.total)))
	return len(p), nil
}

func hashOf(path string) (string, error) {
	in, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer in.Close()
	sum := sha256.New()
	_, err = io.Copy(sum, in)
	return hex.EncodeToString(sum.Sum(nil)), err
}

// Describe lists files for a release: "program/windows/amd64=path" and so on.
// Each path ends in .gz.
func Describe(files []string) ([]File, error) {
	out := []File{}
	for _, line := range files {
		kind, path, ok := strings.Cut(line, "=")
		if !ok || !strings.HasSuffix(path, ".gz") {
			return nil, fmt.Errorf("%q should be KIND=FILE.gz", line)
		}
		f := File{For: kind, Name: filepath.Base(path)}
		in, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		sum := sha256.New()
		z, err := gzip.NewReader(in)
		if err == nil {
			f.Size, err = io.Copy(sum, z)
		}
		if err = errors.Join(err, in.Close()); err != nil {
			return nil, err
		}
		f.SHA256 = hex.EncodeToString(sum.Sum(nil))
		out = append(out, f)
	}
	return out, nil
}

// ReplaceProgram puts a new program where the running one is. Windows can't
// replace a program that runs, but can rename it.
func ReplaceProgram(_ context.Context, path, _ string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := os.WriteFile(self+".new", data, 0o755); err != nil {
		return errors.New("YourBook may not write in the folder it is in; move it to one of your own folders")
	}
	if err := os.Remove(self + ".old"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.New("restart YourBook first; the last update isn't in use yet")
	}
	if err := os.Rename(self, self+".old"); err != nil {
		return err
	}
	if err := os.Rename(self+".new", self); err != nil {
		return errors.Join(err, os.Rename(self+".old", self))
	}
	return nil
}
