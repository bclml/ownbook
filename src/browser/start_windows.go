package browser

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// find lists the browsers here, the best one first.
func find() (found []string) {
	for _, name := range []string{`Microsoft\Edge\Application\msedge.exe`, `Google\Chrome\Application\chrome.exe`, `BraveSoftware\Brave-Browser\Application\brave.exe`, `Chromium\Application\chrome.exe`, `Vivaldi\Application\vivaldi.exe`} {
		for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LOCALAPPDATA")} {
			if path := filepath.Join(root, name); root != "" {
				if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
					found = append(found, path)
					break
				}
			}
		}
	}
	return found
}

// start passes two pipes on. Only the browser gets them.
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
	handles := []syscall.Handle{syscall.Handle(theirs.Fd()), syscall.Handle(mine.Fd())}
	for _, h := range handles {
		if err := syscall.SetHandleInformation(h, syscall.HANDLE_FLAG_INHERIT, syscall.HANDLE_FLAG_INHERIT); err != nil {
			return nil, nil, nil, err
		}
	}
	cmd := exec.Command(program, append([]string{fmt.Sprintf("--remote-debugging-io-pipes=%d,%d", handles[0], handles[1])}, args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{AdditionalInheritedHandles: handles}
	if err := cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return nil, nil, nil, err
	}
	return in, out, cmd.Wait, nil
}
