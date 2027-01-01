// Package tools finds other programs that YourBook can use if they are there.
// YourBook works without all of them. None is ever installed by itself.
package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// Tool is another program.
type Tool struct {
	Name  string `json:"name"`
	For   string `json:"for"`
	Site  string `json:"site"` // where its makers give it away
	Found bool   `json:"found"`
}

var known = []Tool{
	{Name: "ffmpeg", For: "Makes smaller copies of videos, and changes videos and sound into other kinds of file", Site: "https://ffmpeg.org"},
	{Name: "tesseract", For: "Reads the text in photos of papers and receipts", Site: "https://github.com/tesseract-ocr/tesseract"},
	{Name: "pdftoppm", For: "Together with tesseract, reads scanned PDF files", Site: "https://poppler.freedesktop.org"},
	{Name: "whisper-cli", For: "Understands what you say to YourBook", Site: "https://github.com/ggml-org/whisper.cpp"},
	{Name: "smartctl", For: "Looks more closely at the health of your drives", Site: "https://www.smartmontools.org"},
	{Name: "tor", For: "Finds friends when nothing else works", Site: "https://www.torproject.org"},
}

// List tells which of them are here.
func List() []Tool {
	out := append([]Tool{}, known...)
	for i := range out {
		out[i].Found = Find(out[i].Name) != ""
	}
	return out
}

// Find looks for a program in a folder of its own beside YourBook, and then where
// this computer keeps its programs. It returns nothing if it isn't there.
func Find(name string) string {
	file := name
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	if self, err := os.Executable(); err == nil {
		beside := filepath.Join(filepath.Dir(self), name, file)
		if info, err := os.Stat(beside); err == nil && info.Mode().IsRegular() {
			return beside
		}
	}
	found, err := exec.LookPath(file)
	if err != nil {
		return ""
	}
	return found
}

// Quiet prepares a program that runs behind everything else, without a window.
func Quiet(ctx context.Context, program string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, program, args...)
	quiet(cmd)
	return cmd
}
