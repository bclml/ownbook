package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"time"

	"github.com/bclml/ownbook/src/box"
	"github.com/bclml/ownbook/src/netinfo"
	"github.com/bclml/ownbook/src/web"
)

func runBox(ctx context.Context, o options) error {
	listener, err := net.Listen("tcp", o.web)
	if err != nil {
		return fmt.Errorf("open your page (is Ownbook already running?): %w", err)
	}
	page, err := web.New(o.home, listener.Addr(), box.Options{Listen: o.listen, STUN: netinfo.DefaultSTUN})
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	server := &http.Server{Handler: page, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		server.Close()
	}()
	fmt.Fprintf(o.out, "Ownbook is running. Your page is private to this computer:\n\n    %s\n\nPress Ctrl+C to stop.\n", page.URL())
	if !o.noBrowser {
		openBrowser(page.URL())
	}
	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return errors.Join(err, page.Close())
}

// openBrowser is a convenience: the address is also printed.
func openBrowser(url string) {
	name, args := "xdg-open", []string{url}
	switch runtime.GOOS {
	case "windows":
		name, args = "rundll32", []string{"url.dll,FileProtocolHandler", url}
	case "darwin":
		name = "open"
	}
	if cmd := exec.Command(name, args...); cmd.Start() == nil {
		go cmd.Wait()
	}
}
