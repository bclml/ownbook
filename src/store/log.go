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

// Log is a file of JSON events, one per line.
type Log struct {
	mu   sync.Mutex
	file *os.File
	size int64
}

// Open reads every stored event in order, then leaves the log ready to append.
// An incomplete last line, left by a power cut, is discarded.
func Open(path string, replay func(event json.RawMessage) error) (*Log, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	l := &Log{file: file}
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
		event, rest, complete := bytes.Cut(data, []byte("\n"))
		if !complete {
			break
		}
		if !json.Valid(event) {
			return fmt.Errorf("line %d is damaged", line)
		}
		if err := replay(event); err != nil {
			return fmt.Errorf("line %d: %w", line, err)
		}
		l.size += int64(len(event)) + 1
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
	line, err := json.Marshal(event)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err = l.file.Write(line)
	if err == nil {
		err = l.file.Sync()
	}
	if err != nil {
		return errors.Join(err, l.rewind())
	}
	l.size += int64(len(line))
	return nil
}

// Close closes the file.
func (l *Log) Close() error { return l.file.Close() }
