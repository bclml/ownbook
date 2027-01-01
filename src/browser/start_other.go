//go:build !windows

package browser

import (
	"io"
	"os"
	"os/exec"
)

// find lists the browsers here, the best one first. Ubuntu knows the first ones.
func find() (found []string) {
	for _, name := range []string{"google-chrome", "google-chrome-stable", "microsoft-edge", "brave-browser", "vivaldi", "chromium", "chromium-browser",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge", "/Applications/Chromium.app/Contents/MacOS/Chromium", "/Applications/Brave Browser.app/Contents/MacOS/Brave Browser"} {
		if path, err := exec.LookPath(name); err == nil {
			found = append(found, path)
		}
	}
	return found
}

// start passes two pipes on, as the files 3 and 4 that the browser expects.
func start(program string, args []string) (io.ReadCloser, io.WriteCloser, func() error, error) {
	theirs, out, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, err
	}
	defer theirs.Close()
	in, mine, err := os.Pipe()
	if err != nil {
		out.Close()
		return nil, nil, nil, err
	}
	defer mine.Close()
	cmd := exec.Command(program, args...)
	cmd.ExtraFiles = []*os.File{theirs, mine}
	if err := cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return nil, nil, nil, err
	}
	return in, out, cmd.Wait, nil
}
