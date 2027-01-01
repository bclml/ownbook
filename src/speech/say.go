package speech

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/bclml/yourbook/src/tools"
)

// Mouth speaks with the voice that the computer already has, so nothing has to
// be downloaded. What it said before is kept in memory, as a phone menu says the
// same again and again.
type Mouth struct {
	mu   sync.Mutex
	said map[string][]byte
}

// The words go in through the program's input, never through its arguments or
// the script, as a caller's own words can be part of them.
const windowsVoice = `$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Speech
$text=(New-Object IO.StreamReader([Console]::OpenStandardInput(),[Text.Encoding]::UTF8)).ReadToEnd()
$s=New-Object System.Speech.Synthesis.SpeechSynthesizer
$s.SetOutputToWaveFile($env:YOURBOOK_SAY,(New-Object System.Speech.AudioFormat.SpeechAudioFormatInfo(8000,[System.Speech.AudioFormat.AudioBitsPerSample]::Sixteen,[System.Speech.AudioFormat.AudioChannel]::Mono)))
$s.Speak($text)
$s.Dispose()`

var errNoVoice = errors.New("this computer has no voice. On Linux, install espeak-ng")

// Say gives 16-bit samples, 8000 a second, which is how phone lines sound.
func (m *Mouth) Say(ctx context.Context, text string) ([]byte, error) {
	if text = strings.Join(strings.Fields(text), " "); text == "" || len(text) > 2000 {
		return nil, errors.New("nothing to say")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.said[text]; ok {
		return s, nil
	}
	dir, err := os.MkdirTemp("", "yourbook-say-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "say.wav")
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	name, args := "", []string{}
	switch runtime.GOOS {
	case "windows":
		name, args = "powershell", []string{"-NoProfile", "-NonInteractive", "-Command", windowsVoice}
	case "darwin":
		name, args = "say", []string{"-f", "-", "-o", file, "--file-format=WAVE", "--data-format=LEI16@8000"}
	default:
		for _, n := range []string{"espeak-ng", "espeak"} {
			if name == "" && tools.Find(n) != "" {
				name, args = n, []string{"--stdin", "-w", file}
			}
		}
	}
	run := tools.Find(name)
	if name == "" || run == "" {
		return nil, errNoVoice
	}
	cmd := tools.Quiet(ctx, run, args...)
	cmd.Env = append(os.Environ(), "YOURBOOK_SAY="+file)
	cmd.Stdin = strings.NewReader(text)
	if err := cmd.Run(); err != nil {
		return nil, errors.New("this computer's voice didn't work")
	}
	wav, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	samples, err := phoneSound(wav)
	if err != nil {
		return nil, err
	}
	if len(m.said) > 60 || m.said == nil {
		m.said = map[string][]byte{}
	}
	m.said[text] = samples
	return samples, nil
}

// phoneSound reads a WAV file with one channel of 16-bit samples, and brings it
// to 8000 a second.
func phoneSound(wav []byte) ([]byte, error) {
	bad := errors.New("this computer's voice didn't work")
	if len(wav) < 12 || string(wav[:4]) != "RIFF" {
		return nil, bad
	}
	rate := 0
	for at := 12; at+8 <= len(wav); {
		size, body := int(binary.LittleEndian.Uint32(wav[at+4:])), wav[at+8:]
		// Programs that write to a pipe can't know the size, and say too much.
		size = max(0, min(size, len(body)))
		switch {
		case bytes.HasPrefix(wav[at:], []byte("fmt ")) && size >= 16:
			if binary.LittleEndian.Uint16(body[2:]) != 1 || binary.LittleEndian.Uint16(body[14:]) != 16 {
				return nil, bad
			}
			rate = int(binary.LittleEndian.Uint32(body[4:]))
		case bytes.HasPrefix(wav[at:], []byte("data")):
			if rate < 8000 || rate > 96000 {
				return nil, bad
			}
			return slower(body[:size&^1], rate), nil
		}
		at += 8 + size + size&1
	}
	return nil, bad
}

// slower gives the middle of all samples that fall into each new one, which
// also takes out tones that a phone line can't carry.
func slower(in []byte, rate int) []byte {
	if rate == 8000 {
		return in
	}
	n := len(in) / 2
	out := make([]byte, 0, n*8000/rate*2)
	for i := 0; i*rate/8000 < n; i++ {
		from, to := i*rate/8000, min(n, max((i+1)*rate/8000, i*rate/8000+1))
		sum := 0
		for j := from; j < to; j++ {
			sum += int(int16(binary.LittleEndian.Uint16(in[2*j:])))
		}
		out = binary.LittleEndian.AppendUint16(out, uint16(int16(sum/(to-from))))
	}
	return out
}
