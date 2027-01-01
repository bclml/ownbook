//go:build !windows

package startup

import (
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func programPath() (string, error) {
	own, err := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		return filepath.Join(own, "Library", "Application Support", "Ownbook", "ownbook"), err
	}
	return filepath.Join(own, ".local", "bin", "ownbook"), err
}

func startFile() (string, error) {
	own, err := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		return filepath.Join(own, "Library", "LaunchAgents", "ownbook.plist"), err
	}
	return filepath.Join(own, ".config", "autostart", "ownbook.desktop"), err
}

func register(path string) error {
	file, err := startFile()
	if err != nil {
		return err
	}
	var content string
	if runtime.GOOS == "darwin" {
		var safe strings.Builder
		if err := xml.EscapeText(&safe, []byte(path)); err != nil {
			return err
		}
		content = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>ownbook</string>
<key>ProgramArguments</key><array><string>` + safe.String() + `</string><string>run</string><string>-no-browser</string></array>
<key>RunAtLoad</key><true/>
</dict></plist>
`
	} else {
		if strings.ContainsAny(path, "\"\\`$%\n") {
			return errors.New("the folder's name has characters that can't be used here")
		}
		content = "[Desktop Entry]\nType=Application\nName=Ownbook\nExec=\"" + path + "\" run -no-browser\nTerminal=false\n"
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, []byte(content), 0o644)
}

func unregister() error {
	file, err := startFile()
	if err != nil {
		return err
	}
	if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func registered() bool {
	file, err := startFile()
	if err != nil {
		return false
	}
	_, err = os.Stat(file)
	return err == nil
}
