// Package store keeps a box's history as an append-only log of events.
package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
)

// lineLabel ties each event to its place, so that lines cannot be swapped.
func lineLabel(n int) string { return fmt.Sprintf("ownbook log line %d", n) }

// Log is a file of encrypted JSON events, one per line.
type Log struct {
	mu    sync.Mutex
	lock  Lock
	file  *os.File
	size  int64
	lines int
}

// Open reads every stored event in order, then leaves the log ready to append.
// An incomplete last line, left by a power cut, is discarded.
func Open(path string, lock Lock, replay func(event json.RawMessage) error) (*Log, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	l := &Log{file: file, lock: lock}
	if err := l.load(replay); err != nil {
		file.Close()
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return l, nil
}

func (l *Log) load(replay func(json.RawMessage) error) error {
	data, err := io.ReadAll(l.file)
	if err != nil {
		return err
	}
	for line := 1; ; line++ {
		stored, rest, complete := bytes.Cut(data, []byte("\n"))
		if !complete {
			break
		}
		event, err := l.lock.open(lineLabel(line), stored)
		if err != nil || !json.Valid(event) {
			return fmt.Errorf("line %d is damaged", line)
		}
		if err := replay(event); err != nil {
			return fmt.Errorf("line %d: %w", line, err)
		}
		l.size += int64(len(stored)) + 1
		l.lines = line
		data = rest
	}
	return l.rewind()
}

func (l *Log) rewind() error {
	if err := l.file.Truncate(l.size); err != nil {
		return err
	}
	_, err := l.file.Seek(l.size, io.SeekStart)
	return err
}

// Append stores an event and returns once it is safely on disk.
func (l *Log) Append(event any) error {
	plain, err := json.Marshal(event)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	line, err := l.lock.seal(lineLabel(l.lines+1), plain)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	_, err = l.file.Write(line)
	if err == nil {
		err = l.file.Sync()
	}
	if err != nil {
		return errors.Join(err, l.rewind())
	}
	l.size += int64(len(line))
	l.lines++
	return nil
}

// Close closes the file.
func (l *Log) Close() error { return l.file.Close() }

// EncryptLog locks a log that may still have plain lines.
func EncryptLog(path string, lock Lock) error {
	var out []byte
	old, err := Open(path, lock, func(event json.RawMessage) error {
		line, err := lock.seal(lineLabel(bytes.Count(out, []byte("\n"))+1), event)
		out = append(append(out, line...), '\n')
		return err
	})
	if err != nil {
		return err
	}
	if err := old.Close(); err != nil {
		return err
	}
	return Replace(path, out)
}

// Rewrite replaces a closed log by these events, all at once.
func Rewrite(path string, lock Lock, events []any) error {
	var out []byte
	for n, event := range events {
		plain, err := json.Marshal(event)
		if err != nil {
			return err
		}
		line, err := lock.seal(lineLabel(n+1), plain)
		if err != nil {
			return err
		}
		out = append(append(out, line...), '\n')
	}
	return Replace(path, out)
}
