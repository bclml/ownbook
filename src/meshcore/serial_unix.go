//go:build linux || darwin

package meshcore

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Ports lists what is plugged in, without opening anything.
func Ports() []Port {
	out, found := []Port{}, map[string]bool{}
	// Linux also has names that say what a device is, and that stay the same
	// when something else is plugged in first.
	named, _ := filepath.Glob("/dev/serial/by-id/*")
	for _, path := range named {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			found[real] = true
		}
		name := strings.TrimPrefix(filepath.Base(path), "usb-")
		if at := strings.LastIndex(name, "-if"); at > 0 {
			name = name[:at]
		}
		out = append(out, Port{ID: path, Name: strings.ReplaceAll(name, "_", " ")})
	}
	for _, pattern := range []string{"/dev/ttyACM*", "/dev/ttyUSB*", "/dev/cu.usb*", "/dev/cu.wchusb*", "/dev/cu.SLAB*"} {
		paths, _ := filepath.Glob(pattern)
		for _, path := range paths {
			if !found[path] {
				out = append(out, Port{ID: path, Name: "USB device"})
			}
		}
	}
	return out
}

type serialPort struct {
	path string
	mu   sync.RWMutex // held for reading while the descriptor is in use
	fd   int
	once sync.Once
	done chan struct{}
}

func openSerial(port string) (io.ReadWriteCloser, error) {
	if !strings.HasPrefix(port, "/dev/") || strings.Contains(port, "..") {
		return nil, errors.New("not a USB port")
	}
	fd, err := unix.Open(port, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	t, err := unix.IoctlGetTermios(fd, getTermios)
	if err == nil {
		t.Iflag, t.Oflag, t.Lflag = 0, 0, 0
		t.Cflag = unix.CS8 | unix.CREAD | unix.CLOCAL | unix.HUPCL
		t.Cc[unix.VMIN], t.Cc[unix.VTIME] = 0, 0
		setSpeed(t)
		err = unix.IoctlSetTermios(fd, setTermios, t)
	}
	if err != nil {
		unix.Close(fd)
		return nil, err
	}
	// Both lines that say "a computer is here", see serial_windows.go. A device
	// that has none of them works as well.
	_ = unix.IoctlSetPointerInt(fd, unix.TIOCMBIS, unix.TIOCM_DTR|unix.TIOCM_RTS)
	return &serialPort{path: port, fd: fd, done: make(chan struct{})}, nil
}

// use runs something with the descriptor, unless the port was closed.
func (s *serialPort) use(do func(fd int) (int, error)) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.fd < 0 {
		return 0, os.ErrClosed
	}
	return do(s.fd)
}

func (s *serialPort) Read(p []byte) (int, error) {
	for idle := 1; ; idle++ {
		n, err := s.use(func(fd int) (int, error) { return unix.Read(fd, p) })
		if n > 0 {
			return n, nil
		}
		if err != nil && !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.EINTR) {
			return 0, err
		}
		if idle%50 == 0 { // a device that was pulled out can look like a silent one
			if _, err := os.Stat(s.path); err != nil {
				return 0, err
			}
		}
		select {
		case <-s.done:
			return 0, io.EOF
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (s *serialPort) Write(p []byte) (int, error) {
	sent := 0
	for end := time.Now().Add(3 * time.Second); sent < len(p); {
		n, err := s.use(func(fd int) (int, error) { return unix.Write(fd, p[sent:]) })
		if sent += max(n, 0); err != nil && !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.EINTR) {
			return sent, err
		}
		if sent < len(p) {
			if time.Now().After(end) {
				return sent, io.ErrShortWrite
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	return sent, nil
}

func (s *serialPort) Close() (err error) {
	s.once.Do(func() {
		close(s.done)
		s.mu.Lock()
		defer s.mu.Unlock()
		err, s.fd = unix.Close(s.fd), -1
	})
	return err
}
