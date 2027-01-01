package box

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/png" // signatures are kept this way
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/media"
	"github.com/bclml/yourbook/src/pdf"
	"github.com/bclml/yourbook/src/tools"
)

// This file is about new files that YourBook makes from others. They go into the
// library beside the originals, which never change.

const signatureLabel = "ownbook signature"

// keepFile puts one new file in the library.
func (b *Box) keepFile(ctx context.Context, name, album string, in io.Reader) (string, error) {
	b.storing.RLock()
	defer b.storing.RUnlock()
	store, err := b.mainStore()
	if err != nil {
		return "", err
	}
	f := backup.File{Path: path.Base(strings.ReplaceAll(name, `\`, "/")), Size: -1, Modified: time.Now().UTC()}
	if _, err := backup.Fill(ctx, &f, in, store); err != nil {
		return "", err
	}
	if f.Size == 0 {
		return "", errors.New("the new file is empty")
	}
	if _, err := store.Save(backup.Snapshot{Source: "made", Import: album, Time: time.Now().UTC(), Files: []backup.File{f}}); err != nil {
		return "", err
	}
	l, err := b.Library()
	if err != nil {
		return "", err
	}
	return l.IDOf(f), nil
}

// Where files are from that no backup brought.
const (
	ByHand   = "Added by hand"
	ByGuests = "From guests"
)

// AddFile puts a file that someone chose in their browser in the library.
func (b *Box) AddFile(ctx context.Context, name string, in io.Reader) (string, error) {
	if name = strings.TrimSpace(name); name == "" || len(name) > 250 {
		return "", errors.New("the file needs a name of up to 250 letters")
	}
	return b.keepFile(ctx, name, ByHand, in)
}

// PDFPart is some pages of a document.
type PDFPart struct {
	ID    string `json:"id"`
	Pages string `json:"pages"` // such as "1-3, 7", or empty for all
}

// PDFOrder says what the new document is like.
type PDFOrder struct {
	Parts []PDFPart         `json:"parts"`
	Turn  int               `json:"turn"` // degrees
	Fill  map[string]string `json:"fill"` // in the first part
	Marks []pdf.Mark        `json:"marks"`
	Name  string            `json:"name"`
}

// PDFInfo is what the page needs to know.
type PDFInfo struct {
	Pages  int         `json:"pages"`
	Fields []pdf.Field `json:"fields"`
	Shows  bool        `json:"shows"` // pages can be drawn here
	Signed bool        `json:"signed"`
}

func (b *Box) openPDF(id string) (*pdf.Doc, string, error) {
	i, in, err := b.OpenItem(id)
	if err != nil {
		return nil, "", err
	}
	defer in.Close()
	if i.Size > pdf.MaxFile {
		return nil, "", errors.New("this PDF is too big to change")
	}
	data, err := io.ReadAll(io.LimitReader(in, pdf.MaxFile))
	if err != nil {
		return nil, "", err
	}
	d, err := pdf.Open(data)
	return d, i.Name, err
}

// PDF looks into a document.
func (b *Box) PDF(id string) (PDFInfo, error) {
	d, _, err := b.openPDF(id)
	if err != nil {
		return PDFInfo{}, err
	}
	sign, _ := b.Signature() // without one, they can draw it now
	return PDFInfo{Pages: d.Pages(), Fields: d.Fields(), Shows: tools.Find("pdftoppm") != "", Signed: sign != nil}, nil
}

// PDFPage draws one page, if the box can.
func (b *Box) PDFPage(ctx context.Context, id string, page int) ([]byte, error) {
	program := tools.Find("pdftoppm")
	if program == "" {
		return nil, media.ErrCannotDraw
	}
	_, in, err := b.OpenItem(id)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	n := strconv.Itoa(page + 1)
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := tools.Quiet(ctx, program, "-scale-to", "1100", "-cropbox", "-png", "-f", n, "-l", n, "-")
	cmd.Stdin = in
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return nil, media.ErrCannotDraw
	}
	return out, nil
}

// MakePDF makes a new document, and returns its place in the library.
func (b *Box) MakePDF(ctx context.Context, o PDFOrder) (string, error) {
	if len(o.Parts) == 0 || len(o.Parts) > 100 {
		return "", errors.New("choose a PDF")
	}
	if o.Turn%90 != 0 {
		return "", errors.New("pages turn by 90 degrees")
	}
	picks, whole, docs, named := []pdf.Pick{}, len(o.Parts) == 1 && o.Turn == 0, map[string]*pdf.Doc{}, ""
	for n, part := range o.Parts {
		d := docs[part.ID]
		if d == nil {
			var name string
			var err error
			if d, name, err = b.openPDF(part.ID); err != nil {
				return "", fmt.Errorf("part %d: %w", n+1, err)
			}
			docs[part.ID] = d
			if n == 0 {
				named = name
				if err := d.Fill(o.Fill); err != nil {
					return "", err
				}
				if len(o.Marks) > 0 {
					sign, err := b.Signature()
					if err != nil {
						return "", err
					}
					if err := d.Put(o.Marks, sign); err != nil {
						return "", err
					}
				}
			}
		}
		pages, err := pagesOf(part.Pages, d.Pages())
		if err != nil {
			return "", err
		}
		whole = whole && strings.TrimSpace(part.Pages) == ""
		for _, p := range pages {
			picks = append(picks, pdf.Pick{Doc: d, Page: p, Turn: o.Turn})
		}
	}
	var out []byte
	var err error
	if whole { // everything else in the file stays too
		out, err = docs[o.Parts[0].ID].Save()
	} else {
		out, err = pdf.Build(picks)
	}
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(o.Name)
	if name == "" {
		name = strings.TrimSuffix(named, path.Ext(named)) + " changed"
	}
	if r := []rune(name); len(r) > 150 {
		name = string(r[:150])
	}
	return b.keepFile(ctx, strings.TrimSuffix(name, ".pdf")+".pdf", "Made with YourBook", bytes.NewReader(out))
}

// pagesOf reads "1-3, 7". Pages go in the order they are written, so "3-1"
// turns the order around.
func pagesOf(s string, count int) ([]int, error) {
	out := []int{}
	if strings.TrimSpace(s) == "" {
		for i := range count {
			out = append(out, i)
		}
		return out, nil
	}
	for _, p := range strings.Split(s, ",") {
		a, z, ok := strings.Cut(p, "-")
		if !ok {
			z = a
		}
		from, err1 := strconv.Atoi(strings.TrimSpace(a))
		to, err2 := strconv.Atoi(strings.TrimSpace(z))
		if err1 != nil || err2 != nil || from < 1 || to < 1 || from > count || to > count || len(out) > 20000 {
			return nil, fmt.Errorf("write the pages like 1-3, 7. There are %d", count)
		}
		for step := 1; ; from += step {
			if from > to {
				step = -1
			}
			out = append(out, from-1)
			if from == to {
				break
			}
		}
	}
	return out, nil
}

// SetSignature keeps the person's signature, a picture with a clear
// background. It stays on the box, locked like everything else. An empty one
// removes it.
func (b *Box) SetSignature(png []byte) error {
	file := b.home.Path(home.SignatureFile)
	if len(png) > 0 {
		c, kind, err := image.DecodeConfig(bytes.NewReader(png))
		if err != nil || kind != "png" || c.Width > 2000 || c.Height > 2000 {
			return errors.New("that is not a signature")
		}
	}
	return b.lock.Write(file, signatureLabel, png)
}

// Signature gives it, or nil.
func (b *Box) Signature() (image.Image, error) {
	data, err := b.lock.Read(b.home.Path(home.SignatureFile), signatureLabel)
	if err != nil || len(data) == 0 {
		return nil, missingIsFine(err)
	}
	p, _, err := image.Decode(bytes.NewReader(data))
	return p, err
}

func missingIsFine(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Batch is a pile of files that get another kind, one after the other.
type Batch struct {
	All      int    `json:"all"`
	Done     int    `json:"done"`
	To       string `json:"to"`
	Problems int    `json:"problems"`
	Last     string `json:"last,omitempty"` // the last problem
	Busy     bool   `json:"busy"`
}

const maxBatch = 2000

// ChangeAll starts a pile. The new files go into the library.
func (b *Box) ChangeAll(ctx context.Context, ids []string, to string) error {
	if len(ids) == 0 || len(ids) > maxBatch {
		return fmt.Errorf("choose up to %d files", maxBatch)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.batch.Busy {
		return errors.New("another pile is not finished yet")
	}
	ctx, stop := context.WithCancel(ctx)
	b.batch, b.stopBatch = Batch{All: len(ids), To: to, Busy: true}, stop
	b.loops.Go(func() {
		defer stop()
		for _, id := range ids {
			if ctx.Err() != nil {
				break
			}
			err := b.changeOne(ctx, id, to)
			b.mu.Lock()
			if b.batch.Done++; err != nil && ctx.Err() == nil {
				b.batch.Problems++
				b.batch.Last = err.Error()
			}
			b.mu.Unlock()
		}
		b.mu.Lock()
		b.batch.Busy = false
		b.mu.Unlock()
	})
	return nil
}

func (b *Box) changeOne(ctx context.Context, id, to string) error {
	name, out, clean, err := b.Change(ctx, id, to)
	if err != nil {
		return err
	}
	defer clean()
	_, err = b.keepFile(ctx, filepath.Base(name), "Made with YourBook", out)
	return err
}

// BatchNow tells how far it is. Stop ends it after the file it is at.
func (b *Box) BatchNow(stop bool) Batch {
	b.mu.Lock()
	defer b.mu.Unlock()
	if stop && b.stopBatch != nil {
		b.stopBatch()
	}
	return b.batch
}
