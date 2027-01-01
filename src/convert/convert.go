// Package convert changes videos, sound and pictures into other kinds of file,
// and reads text in pictures. It uses ffmpeg and tesseract if they are there.
//
// Files in the library are locked. ffmpeg reads them from a private address on
// this computer, so the originals are never written out unlocked. Only the
// result is, for a moment, in a folder that is deleted afterwards.
package convert

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/tools"
)

// Source opens a file to read.
type Source func() (io.ReadSeekCloser, error)

// ErrMissing means that the program for it isn't on this computer.
var ErrMissing = errors.New("this needs another program on the computer your box runs on; see Hardware")

// feed offers a file at an address that only this computer can reach and nobody
// can guess.
func feed(open Source) (address string, stop func(), err error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	path := "/" + rand.Text()
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		in, err := open()
		if err != nil {
			http.Error(w, "not available", http.StatusNotFound)
			return
		}
		defer in.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "", time.Time{}, in)
	})}
	go server.Serve(l)
	return "http://" + l.Addr().String() + path, func() { server.Close() }, nil
}

func ffmpeg(ctx context.Context, args ...string) error {
	program := tools.Find("ffmpeg")
	if program == "" {
		return ErrMissing
	}
	cmd := tools.Quiet(ctx, program, append([]string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y"}, args...)...)
	var said bytes.Buffer
	cmd.Stderr = &said
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// What it says can hold the private address; only the last line matters.
		lines := strings.Split(strings.TrimSpace(said.String()), "\n")
		return fmt.Errorf("this file could not be changed: %s", strings.TrimSpace(lines[len(lines)-1]))
	}
	return nil
}

// Encoders that use the graphics part of a computer, and then the slow ones.
// Different builds of ffmpeg have different ones.
var encoders = []struct {
	name, pixels string
	fast         bool
	options      []string
}{
	{"h264_qsv", "nv12", true, []string{"-global_quality", "26"}},
	{"h264_nvenc", "yuv420p", true, []string{"-cq", "28", "-b:v", "0"}},
	{"h264_videotoolbox", "yuv420p", true, []string{"-b:v", "2500k"}},
	{"h264_amf", "nv12", true, []string{"-b:v", "2500k"}},
	{"libx264", "yuv420p", false, []string{"-preset", "veryfast", "-crf", "26"}},
	{"libopenh264", "yuv420p", false, []string{"-b:v", "2500k"}},
}

var choice struct {
	sync.Mutex
	done  bool
	index int
}

// encoder finds the first one that really works here.
func encoder(ctx context.Context) (int, error) {
	choice.Lock()
	defer choice.Unlock()
	if choice.done && choice.index < len(encoders) {
		return choice.index, nil
	}
	if tools.Find("ffmpeg") == "" {
		return 0, ErrMissing
	}
	for i, e := range encoders {
		test, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := ffmpeg(test, "-f", "lavfi", "-i", "testsrc2=size=640x360:duration=0.3", "-pix_fmt", e.pixels, "-c:v", e.name, "-f", "null", "-")
		cancel()
		if err == nil {
			choice.done, choice.index = true, i
			return i, nil
		}
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
	}
	return 0, errors.New("this ffmpeg can't make videos for browsers")
}

// Quick reports whether videos can be changed without keeping the computer busy
// for hours.
func Quick(ctx context.Context) bool {
	i, err := encoder(ctx)
	return err == nil && encoders[i].fast
}

// Kinds are what Change can make, and how a browser should treat them.
var Kinds = map[string]string{"mp4": "video/mp4", "mp3": "audio/mpeg", "m4a": "audio/mp4", "wav": "audio/wav", "jpg": "image/jpeg", "png": "image/png"}

// plain are the kinds of file ffmpeg may read. Others, such as playlists, can
// point to addresses at home, and a file can come from anyone.
const plain = "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,mpegts,mpeg,mpegvideo,asf,flv,ogg,mp3,aac,flac,wav,w64,aiff,amr,ape,wv,caf,au,dv,m4v,h264,hevc,gif,jpeg_pipe,png_pipe,webp_pipe,bmp_pipe,tiff_pipe"

// Change makes another kind of file, and hands it over opened. Closing it
// deletes it.
func Change(ctx context.Context, open Source, kind string) (*os.File, func(), error) {
	args := []string{"-map_metadata", "-1"}
	switch kind {
	case "mp4":
		i, err := encoder(ctx)
		if err != nil {
			return nil, nil, err
		}
		e := encoders[i]
		args = append(args, "-map", "0:v:0", "-map", "0:a:0?", "-vf", "scale=-2:'trunc(min(720,ih)/2)*2',format="+e.pixels, "-c:v", e.name)
		args = append(append(args, e.options...), "-c:a", "aac", "-b:a", "128k", "-ac", "2", "-movflags", "+faststart")
	case "mp3":
		args = append(args, "-vn", "-c:a", "libmp3lame", "-q:a", "2")
	case "m4a":
		args = append(args, "-vn", "-c:a", "aac", "-b:a", "192k")
	case "wav":
		args = append(args, "-vn")
	case "jpg", "png":
		args = append(args, "-frames:v", "1", "-q:v", "3", "-update", "1")
	default:
		return nil, nil, errors.New("YourBook can't make that kind of file")
	}
	address, stop, err := feed(open)
	if err != nil {
		return nil, nil, err
	}
	defer stop()
	dir, err := os.MkdirTemp("", "yourbook")
	if err != nil {
		return nil, nil, err
	}
	clean := func() { os.RemoveAll(dir) }
	out := filepath.Join(dir, "out."+kind)
	if err := ffmpeg(ctx, append(append([]string{"-protocol_whitelist", "http,tcp", "-format_whitelist", plain, "-i", address}, args...), out)...); err != nil {
		clean()
		return nil, nil, err
	}
	f, err := os.Open(out)
	if err != nil {
		clean()
		return nil, nil, err
	}
	return f, func() { f.Close(); clean() }, nil
}

const maxPages = 20 // of one scanned document

// CanChange reports whether this computer can make other kinds of files.
func CanChange() bool { return tools.Find("ffmpeg") != "" }

// CanRead reports whether text in pictures can be read here.
func CanRead() bool { return tools.Find("tesseract") != "" }

// Text reads the text in a picture.
func Text(ctx context.Context, picture io.Reader) (string, error) {
	program := tools.Find("tesseract")
	if program == "" {
		return "", ErrMissing
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := tools.Quiet(ctx, program, append([]string{"stdin", "stdout"}, languages(program)...)...)
	cmd.Stdin = picture
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New("the text in this picture could not be read")
	}
	return strings.TrimSpace(strings.ToValidUTF8(string(out), "")), nil
}

// languages uses every language that is installed, up to three.
func languages(program string) []string {
	out, err := tools.Quiet(context.Background(), program, "--list-langs").Output()
	if err != nil {
		return nil
	}
	use := []string{}
	for _, l := range strings.Fields(string(out)) {
		if len(l) == 3 && l != "osd" && len(use) < 3 {
			use = append(use, l)
		}
	}
	if len(use) == 0 {
		return nil
	}
	return []string{"-l", strings.Join(use, "+")}
}

// Scanned reads the text in the pages of a scanned PDF.
func Scanned(ctx context.Context, document io.Reader) (string, error) {
	program := tools.Find("pdftoppm")
	if program == "" || !CanRead() {
		return "", ErrMissing
	}
	dir, err := os.MkdirTemp("", "yourbook")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	cmd := tools.Quiet(ctx, program, "-r", "150", "-gray", "-png", "-l", fmt.Sprint(maxPages), "-", filepath.Join(dir, "page"))
	cmd.Stdin = document
	if err := cmd.Run(); err != nil {
		return "", errors.New("this PDF could not be read")
	}
	pages, err := filepath.Glob(filepath.Join(dir, "page*.png"))
	if err != nil {
		return "", err
	}
	all := []string{}
	for _, p := range pages {
		in, err := os.Open(p)
		if err != nil {
			return "", err
		}
		text, err := Text(ctx, in)
		in.Close()
		if err != nil {
			return "", err
		}
		all = append(all, text)
	}
	return strings.Join(all, "\n"), nil
}
