package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/startup"
)

const defaultWeb = "127.0.0.1:4750"

// offerInstall asks someone who opened a download whether YourBook should be a
// program of this computer, or whether the installed one should be this one. It
// returns the program to start instead of this one.
func offerInstall() (string, error) {
	if !startup.CanInstall() || startup.Installed() {
		return "", nil
	}
	h, err := home.At("")
	if err != nil {
		return "", err
	}
	declined := h.Path("not-installed")
	installed, same := startup.State()
	if !same {
		question := "Install YourBook on this computer?\n\nIt gets an icon on your desktop and in the Start menu. Choose No to only open it this time."
		if installed {
			question = "Replace the YourBook that is installed with this one?\n\nEverything you keep in YourBook stays."
		} else if startup.Former() {
			question = "Ownbook is now called YourBook. Replace it with this one?\n\nEverything you keep in it stays."
		} else if _, err := os.Stat(declined); err == nil {
			return "", nil
		}
		if !askYes(question) {
			if !installed {
				if err := errors.Join(os.MkdirAll(h.Path(""), 0o700), os.WriteFile(declined, nil, 0o600)); err != nil {
					return "", err
				}
			}
			return "", nil
		}
		if err := closeOther(defaultWeb); err != nil {
			return "", err
		}
	}
	return startup.InstallProgram()
}

// takeOver is for when an older YourBook runs, which can't show this window.
func takeOver(ctx context.Context, address string) (net.Listener, error) {
	if !askYes("An older YourBook is still running. Close it and open this one?\n\nEverything you keep in YourBook stays.") {
		return nil, nil
	}
	if err := closeOther(address); err != nil {
		return nil, err
	}
	var config net.ListenConfig
	for range 50 {
		if l, err := config.Listen(ctx, "tcp", address); err == nil {
			return l, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, errors.New("the older YourBook didn't close")
}

// showRunning asks the YourBook that runs already to open its window, with a web
// page if there is one. Other is true if the person wants their usual browser.
func showRunning(ctx context.Context, address, page string) (shown, other bool) {
	letOthersInFront()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(page))
	if err != nil {
		return false, false
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, false
	}
	defer res.Body.Close()
	return res.StatusCode == http.StatusNoContent, res.StatusCode == http.StatusNotImplemented
}

// uninstall is what Windows runs from its list of programs.
func uninstall(context.Context, []string, io.Reader, io.Writer) error {
	if !startup.CanInstall() {
		return startup.Uninstall()
	}
	if !askYes("Remove YourBook from this computer?\n\nYour backups and what you keep in YourBook stay on your drives. Backups stop.") {
		return nil
	}
	if err := closeOther(defaultWeb); err != nil {
		return err
	}
	return startup.Uninstall()
}

func startProgram(path string) error { return exec.Command(path).Start() }
