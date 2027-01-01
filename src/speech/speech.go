// Package speech turns what someone says into text, on the box itself. It uses
// the free whisper.cpp program, if the person installed it, and a language
// model in one file. The program runs only for the moment it is needed, so it
// takes no memory otherwise. Recordings are deleted right after.
package speech

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/tools"
)

const (
	program   = "whisper-cli"
	from      = "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/"
	maxSound  = 5 << 20
	maxModel  = 1 << 30
	patience  = 90 * time.Second
	modelHead = "lmgg"
)

// Models that fit on most computers. The names are the files' own.
var Models = map[string]string{
	"ggml-tiny.bin": "Tiny, about 80 MB: quick, for short requests on a small computer",
	"ggml-base.bin": "Base, about 150 MB: understands better",
}

// Status tells what is there.
type Status struct {
	Program bool              `json:"program"`
	Model   string            `json:"model,omitempty"`
	Offers  map[string]string `json:"offers"`
	Busy    bool              `json:"busy"`
	Part    float64           `json:"part"`
	Problem string            `json:"problem,omitempty"`
	Site    string            `json:"site"`
}

// Ear is the box's speech recognition.
type Ear struct {
	dir string
	one sync.Mutex // one at a time, because each takes all the computer has

	mu  sync.Mutex
	now Status
}

// New looks for models in dir.
func New(dir string) *Ear { return &Ear{dir: dir} }

func (e *Ear) model() string {
	found, _ := filepath.Glob(filepath.Join(e.dir, "ggml-*.bin"))
	best, size := "", int64(0)
	for _, f := range found {
		if info, err := os.Stat(f); err == nil && info.Size() > size {
			best, size = f, info.Size()
		}
	}
	return best
}

// Status describes it.
func (e *Ear) Status() Status {
	e.mu.Lock()
	s := e.now
	e.mu.Unlock()
	s.Program, s.Offers = tools.Find(program) != "", Models
	if m := e.model(); m != "" {
		s.Model = filepath.Base(m)
	}
	for _, t := range tools.List() {
		if t.Name == program {
			s.Site = t.Site
		}
	}
	return s
}

// Fetch downloads a model in the background.
func (e *Ear) Fetch(ctx context.Context, name string) error {
	if Models[name] == "" {
		return errors.New("choose one of the models")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.now.Busy {
		return errors.New("a model is being downloaded already")
	}
	e.now = Status{Busy: true}
	go func() {
		err := e.fetch(ctx, name)
		e.mu.Lock()
		defer e.mu.Unlock()
		e.now = Status{}
		if err != nil {
			e.now.Problem = err.Error()
		}
	}()
	return nil
}

func (e *Ear) fetch(ctx context.Context, name string) error {
	if err := os.MkdirAll(e.dir, 0o755); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, from+name, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "YourBook")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.New("the model can't be downloaded right now")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.ContentLength <= 0 || res.ContentLength > maxModel {
		return errors.New("the model can't be downloaded right now")
	}
	path := filepath.Join(e.dir, name)
	out, err := os.Create(path + ".part")
	if err != nil {
		return err
	}
	head := make([]byte, len(modelHead))
	if _, err = io.ReadFull(res.Body, head); err == nil && string(head) != modelHead {
		err = errors.New("that is not a speech model")
	}
	if err == nil {
		_, err = out.Write(head)
	}
	if err == nil {
		var n int64
		n, err = io.Copy(out, io.TeeReader(res.Body, e.meter(res.ContentLength)))
		if err == nil && n+int64(len(head)) != res.ContentLength {
			err = errors.New("the download stopped early")
		}
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return errors.Join(err, os.Remove(path+".part"))
	}
	return os.Rename(path+".part", path)
}

type meter struct {
	e           *Ear
	done, total int64
}

func (e *Ear) meter(total int64) io.Writer { return &meter{e: e, total: total} }

func (m *meter) Write(p []byte) (int, error) {
	m.done += int64(len(p))
	m.e.mu.Lock()
	m.e.now.Part = float64(m.done) / float64(m.total)
	m.e.mu.Unlock()
	return len(p), nil
}

// What the program writes for sounds that aren't words.
var noises = regexp.MustCompile(`\[[^\]]*\]|\([^)]*\)|♪`)

// Ready reports whether it can.
func (e *Ear) Ready() bool { return tools.Find(program) != "" && e.model() != "" }

// Hear turns a short recording into text. It must be a WAV file with one
// channel of 16000 samples a second; the page makes it so.
func (e *Ear) Hear(ctx context.Context, wav []byte) (string, error) {
	if len(wav) < 44 || len(wav) > maxSound || !bytes.HasPrefix(wav, []byte("RIFF")) || string(wav[8:12]) != "WAVE" {
		return "", errors.New("that is not a short recording")
	}
	run, model := tools.Find(program), e.model()
	if run == "" || model == "" {
		return "", errors.New("your box can't understand speech yet. See Hardware for what it needs")
	}
	e.one.Lock()
	defer e.one.Unlock()
	f, err := os.CreateTemp("", "yourbook-*.wav")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(wav)
	if err = errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	out, err := tools.Quiet(ctx, run, "-m", model, "-f", f.Name(), "-l", "auto", "-nt", "-np", "-t", fmt.Sprint(max(1, min(8, runtime.NumCPU()-1)))).Output()
	if err != nil {
		return "", errors.New("the speech program didn't work")
	}
	return strings.Join(strings.Fields(noises.ReplaceAllString(string(out), " ")), " "), nil
}
