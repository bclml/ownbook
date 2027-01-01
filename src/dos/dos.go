// Package dos receives backups from computers that still run MS-DOS or FreeDOS
// and are too small for the YourBook system. The program for them is in the
// folder agent.
//
// Packets are UDP, on the home network only. Each starts with "OB", a 1, what
// it is, and (from DOS) the 8 letters of that computer's code. Numbers are
// little-endian. The answer repeats the numbers it belongs to, so a packet that
// comes twice or late does no harm:
//
//	H                                  h name of the box
//	F seq2 size4 time2 date2 len1 name f seq2 S(ame) | G(o on) | N(o)
//	D seq2 offset4 data                d seq2 offset4
//	E seq2 crc4 size4                  e seq2 K(ept) | R(epeat)
//	B                                  b          the backup is complete
//	L                                  l Y size4 name12 | N    next file for it
//	G offset4                          g offset4 data
//	X crc4 size4                       x K | R    it has that file
//
// The connection isn't locked: such a computer can't do that in a useful time.
// So this side accepts only what can do no damage. Files are added, and never
// replace or remove anything, and only files chosen for that computer go out.
package dos

import (
	"archive/zip"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/netinfo"
	"github.com/bclml/yourbook/src/store"
)

const (
	label     = "dos computers"
	block     = 1024
	headSize  = 12
	most      = 10
	waiting   = 200
	quietTime = 2 * time.Minute
)

// Computer is one DOS computer.
type Computer struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Last    time.Time `json:"last,omitzero"` // finished backup
	Files   int       `json:"files"`
	Waiting []Send    `json:"waiting"` // files for it
}

// Send is a file that the computer gets the next time.
type Send struct {
	ID   string `json:"id"`
	Name string `json:"name"` // 8.3
	Size int64  `json:"size"`
}

type kept struct {
	Computer
	Code string            `json:"code"`
	Have map[string]string `json:"have"` // size and date of each file
}

type saved struct {
	Port      int     `json:"port"`
	Computers []*kept `json:"computers"`
}

// Keeper is what this package needs of the box.
type Keeper struct {
	// Owner is shown on the DOS computer.
	Owner string
	// Store is where backups go.
	Store func() (*backup.Store, error)
	// Open reads something in the library.
	Open func(id string) (io.ReadSeekCloser, error)
}

// Service keeps one person's DOS computers.
type Service struct {
	path, host string
	lock       store.Lock
	box        Keeper

	mu    sync.Mutex
	saved saved
	conn  *net.UDPConn
	done  chan struct{}
}

// Open listens if there are any computers.
func Open(file, host string, lock store.Lock, box Keeper) (*Service, error) {
	s := &Service{path: file, host: host, lock: lock, box: box}
	data, err := lock.Read(file, label)
	if err == nil {
		err = json.Unmarshal(data, &s.saved)
	} else if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return nil, fmt.Errorf("DOS computers: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.saved.Computers) > 0 {
		_ = s.listen() // another program has the port; adding one tries again
	}
	return s, nil
}

func (s *Service) listen() error { // the caller holds mu
	if s.conn != nil {
		return nil
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(s.host), Port: s.saved.Port})
	if err != nil {
		return err
	}
	s.saved.Port, s.conn, s.done = conn.LocalAddr().(*net.UDPAddr).Port, conn, make(chan struct{})
	go s.loop(conn, s.done)
	return nil
}

// Close stops listening.
func (s *Service) Close() error {
	s.mu.Lock()
	conn, done := s.conn, s.done
	s.conn = nil
	s.mu.Unlock()
	if conn == nil {
		return nil
	}
	err := conn.Close()
	<-done
	return err
}

func (s *Service) save() error { // the caller holds mu
	data, err := json.Marshal(s.saved)
	if err != nil {
		return err
	}
	return s.lock.Write(s.path, label, data)
}

// Computers lists them.
func (s *Service) Computers() []Computer {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Computer{}
	for _, k := range s.saved.Computers {
		c := k.Computer
		c.Files, c.Waiting = len(k.Have), append([]Send{}, k.Waiting...)
		out = append(out, c)
	}
	return out
}

// Add gives a new computer its own code.
func (s *Service) Add(name string) (Computer, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 40 || strings.ContainsAny(name, `/\`) {
		return Computer{}, errors.New("give the computer a name of up to 40 letters")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.saved.Computers) >= most {
		return Computer{}, fmt.Errorf("there can be %d", most)
	}
	k := &kept{Computer: Computer{ID: rand.Text(), Name: name}, Code: rand.Text()[:8], Have: map[string]string{}}
	if err := s.listen(); err != nil {
		return Computer{}, err
	}
	s.saved.Computers = append(s.saved.Computers, k)
	return k.Computer, s.save()
}

// Remove forgets a computer. Its files stay in the library.
func (s *Service) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved.Computers = slices.DeleteFunc(s.saved.Computers, func(k *kept) bool { return k.ID == id })
	return s.save()
}

func (s *Service) find(id string) (*kept, error) {
	for _, k := range s.saved.Computers {
		if k.ID == id {
			return k, nil
		}
	}
	return nil, errors.New("that computer is not in your list")
}

// Give puts a file of the library in line for a computer.
func (s *Service) Give(id, item, name string, size int64) error {
	if size <= 0 || size > 1<<31-1 {
		return errors.New("DOS can't hold a file of that size")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k, err := s.find(id)
	if err != nil {
		return err
	}
	if len(k.Waiting) >= waiting {
		return errors.New("enough files are waiting already")
	}
	k.Waiting = append(k.Waiting, Send{ID: item, Name: short(name, func(n string) bool {
		return slices.ContainsFunc(k.Waiting, func(w Send) bool { return w.Name == n })
	}), Size: size})
	return s.save()
}

// short makes a DOS name of 8 letters and 3.
func short(name string, used func(string) bool) string {
	clean := func(s string, n int) string {
		s = strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_", r) {
				return r
			}
			return -1
		}, strings.ToUpper(s))
		return s[:min(len(s), n)]
	}
	ext := path.Ext(name)
	base, end := clean(strings.TrimSuffix(name, ext), 8), clean(ext, 3)
	if base == "" || slices.Contains([]string{"CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "LPT1", "LPT2", "LPT3", "LPT4"}, base) {
		base = "FILE"
	}
	join := func(b string) string { return strings.TrimSuffix(b+"."+end, ".") }
	out := join(base)
	for n := 1; used(out); n++ {
		tail := fmt.Sprint("~", n)
		out = join(base[:min(len(base), 8-len(tail))] + tail)
	}
	return out
}

//go:embed readme.txt
var readme string

// Disk writes what goes on the DOS computer, as a zip. Program is OBSYNC.EXE.
func (s *Service) Disk(w io.Writer, id string, program []byte) error {
	s.mu.Lock()
	k, err := s.find(id)
	port, address := s.saved.Port, s.host
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if ip := net.ParseIP(address); ip == nil || ip.IsUnspecified() {
		address = ""
		for _, p := range netinfo.Addresses() {
			if a := p.Addr().Unmap(); a.Is4() && a.IsPrivate() {
				address = a.String()
				break
			}
		}
	}
	if address == "" {
		return errors.New("this box has no address on a home network now")
	}
	config := fmt.Sprintf("; Made by YourBook for %s. Keep it to yourself.\nBOX=%s\nPORT=%d\nCODE=%s\n; Your own address, or DHCP to ask the router\nIP=DHCP\nBACKUP=C:\\\nINBOX=C:\\INBOX\n", ascii(k.Name), address, port, k.Code)
	z := zip.NewWriter(w)
	for _, f := range []struct {
		name string
		data []byte
	}{{"OBSYNC.EXE", program}, {"YOURBOOK.CFG", dosLines(config)}, {"README.TXT", dosLines(readme)}} {
		out, err := z.CreateHeader(&zip.FileHeader{Name: f.name, Method: zip.Store, Modified: time.Now()})
		if err != nil {
			return err
		}
		if _, err := out.Write(f.data); err != nil {
			return err
		}
	}
	return z.Close()
}

func dosLines(s string) []byte { return []byte(strings.ReplaceAll(s, "\n", "\r\n")) }

func ascii(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 || r > 126 {
			return '?'
		}
		return r
	}, s)
}
