// Package tor runs the Tor program so that boxes can find each other when
// nothing else works. Tor needs no account, server or router changes, but it is
// slow, so Ownbook only uses it to pass on addresses.
package tor

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

const startTimeout = 30 * time.Second

var (
	address = regexp.MustCompile(`^[a-z2-7]{56}\.onion$`)
	local   = regexp.MustCompile(`127\.0\.0\.1:[0-9]+`)
)

// ValidAddress reports whether s is a complete private Tor address.
func ValidAddress(s string) bool { return address.MatchString(s) }

// Find looks for the Tor program: beside Ownbook, then where the system keeps
// programs. It returns an empty string if there is none.
func Find() string {
	name := "tor"
	if runtime.GOOS == "windows" {
		name = "tor.exe"
	}
	if self, err := os.Executable(); err == nil {
		beside := filepath.Join(filepath.Dir(self), "tor", name)
		if info, err := os.Stat(beside); err == nil && info.Mode().IsRegular() {
			return beside
		}
	}
	found, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	return found
}

// Tor is a running Tor program.
type Tor struct {
	cmd    *exec.Cmd
	exited chan struct{}
	socks  string

	mu      sync.Mutex // one command at a time
	control net.Conn
	r       *bufio.Reader
}

// Start runs Tor, keeping its files in dir. It does not wait until Tor has
// reached its network: that can take a minute, and requests wait for it.
func Start(ctx context.Context, program, dir string) (_ *Tor, err error) {
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	portFile, cookieFile := filepath.Join(dir, "control-port"), filepath.Join(dir, "control-cookie")
	settings := filepath.Join(dir, "torrc")
	for _, old := range []string{portFile, cookieFile} {
		if err := os.Remove(old); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	// Everything else is given below, so this only stops Tor reading a file of
	// the system's.
	if err := os.WriteFile(settings, nil, 0o600); err != nil {
		return nil, err
	}
	t := &Tor{exited: make(chan struct{})}
	t.cmd = exec.Command(program,
		"-f", settings, "--defaults-torrc", settings,
		"--DataDirectory", filepath.Join(dir, "data"),
		"--SocksPort", "127.0.0.1:auto",
		"--ControlPort", "127.0.0.1:auto", "--ControlPortWriteToFile", portFile,
		"--CookieAuthentication", "1", "--CookieAuthFile", cookieFile,
		"--ClientOnly", "1", "--AvoidDiskWrites", "1",
		"--Log", "err stderr",
		"--__OwningControllerProcess", fmt.Sprint(os.Getpid()))
	hideWindow(t.cmd)
	if err := t.cmd.Start(); err != nil {
		return nil, fmt.Errorf("start Tor: %w", err)
	}
	go func() {
		t.cmd.Wait()
		close(t.exited)
	}()
	defer func() {
		if err != nil {
			t.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	port, err := t.await(ctx, portFile)
	if err != nil {
		return nil, err
	}
	cookie, err := t.await(ctx, cookieFile)
	if err != nil {
		return nil, err
	}
	return t, t.connect(ctx, local.FindString(string(port)), cookie)
}

// await reads a file once Tor has written it.
func (t *Tor) await(ctx context.Context, path string) ([]byte, error) {
	for {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			return data, nil
		}
		select {
		case <-t.exited:
			return nil, errors.New("Tor stopped while starting")
		case <-ctx.Done():
			return nil, errors.New("Tor did not start in time")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (t *Tor) connect(ctx context.Context, at string, cookie []byte) error {
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", at)
	if err != nil {
		return fmt.Errorf("control Tor: %w", err)
	}
	t.control, t.r = c, bufio.NewReader(c)
	if _, err := t.command("AUTHENTICATE " + hex.EncodeToString(cookie)); err != nil {
		return err
	}
	if _, err := t.command("TAKEOWNERSHIP"); err != nil { // stop when Ownbook does
		return err
	}
	lines, err := t.command("GETINFO net/listeners/socks")
	if err != nil {
		return err
	}
	if t.socks = local.FindString(strings.Join(lines, "\n")); t.socks == "" {
		return errors.New("Tor is not accepting connections")
	}
	return nil
}

// command sends one control command and returns its answer without status codes.
func (t *Tor) command(line string) ([]string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.control.SetDeadline(time.Now().Add(startTimeout)); err != nil {
		return nil, err
	}
	if _, err := io.WriteString(t.control, line+"\r\n"); err != nil {
		return nil, err
	}
	var out []string
	for {
		answer, err := t.r.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("control Tor: %w", err)
		}
		answer = strings.TrimRight(answer, "\r\n")
		if len(answer) < 4 {
			return nil, errors.New("Tor gave an unexpected answer")
		}
		if answer[0] != '2' {
			return nil, fmt.Errorf("Tor refused: %s", answer)
		}
		out = append(out, answer[4:])
		if answer[3] == ' ' {
			return out, nil
		}
	}
}

// Publish makes a local address reachable at the private Tor address that
// belongs to a 32-byte seed. The seed is never written to disk.
func (t *Tor) Publish(seed []byte, to string) (string, error) {
	if len(seed) != ed25519.SeedSize || !local.MatchString(to) {
		return "", errors.New("a private Tor address needs a 32-byte seed and a local address")
	}
	key := sha512.Sum512(seed)
	key[0] &= 248
	key[31] = key[31]&63 | 64
	lines, err := t.command("ADD_ONION ED25519-V3:" + base64.StdEncoding.EncodeToString(key[:]) +
		" Flags=Detach,DiscardPK Port=80," + to)
	if err != nil {
		return "", err
	}
	for _, line := range lines {
		if id, ok := strings.CutPrefix(line, "ServiceID="); ok && ValidAddress(id+".onion") {
			return id + ".onion", nil
		}
	}
	return "", errors.New("Tor did not give an address")
}

// Unpublish stops an address from being reachable.
func (t *Tor) Unpublish(onion string) error {
	if !ValidAddress(onion) {
		return errors.New("not a private Tor address")
	}
	_, err := t.command("DEL_ONION " + strings.TrimSuffix(onion, ".onion"))
	return err
}

// Dial connects to someone's private Tor address.
func (t *Tor) Dial(ctx context.Context, onion string) (net.Conn, error) {
	if !ValidAddress(onion) {
		return nil, errors.New("not a private Tor address")
	}
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", t.socks)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { c.SetDeadline(time.Now()) })
	defer stop()
	// SOCKS5 with the name passed as it is, so nothing is looked up outside Tor.
	request := append([]byte{5, 1, 0, 5, 1, 0, 3, byte(len(onion))}, onion...)
	answer := make([]byte, 2+4)
	if _, err = c.Write(append(request, 0, 80)); err == nil {
		_, err = io.ReadFull(c, answer)
	}
	if err == nil && (answer[1] != 0 || answer[3] != 0) {
		err = fmt.Errorf("Tor could not reach that address (code %d)", answer[3])
	}
	if err == nil {
		rest := map[byte]int{1: 4 + 2, 4: 16 + 2}[answer[5]]
		if rest == 0 {
			err = errors.New("Tor gave an unexpected answer")
		} else {
			_, err = io.ReadFull(c, make([]byte, rest))
		}
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// Close stops Tor.
func (t *Tor) Close() error {
	if t.control != nil {
		t.control.Close() // Tor stops by itself once its owner is gone
	}
	select {
	case <-t.exited:
		return nil
	case <-time.After(5 * time.Second):
	}
	err := t.cmd.Process.Kill()
	<-t.exited
	return err
}
