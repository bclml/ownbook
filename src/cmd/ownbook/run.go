package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/bclml/ownbook/src/box"
	"github.com/bclml/ownbook/src/homelink"
	"github.com/bclml/ownbook/src/house"
	"github.com/bclml/ownbook/src/machine"
	"github.com/bclml/ownbook/src/netinfo"
	"github.com/bclml/ownbook/src/store"
	"github.com/bclml/ownbook/src/tor"
	"github.com/bclml/ownbook/src/web"
)

func runBox(ctx context.Context, o options) error {
	if o.withParent {
		// The phone app holds the other end of our input, which closes with it.
		with, stop := context.WithCancel(ctx)
		defer stop()
		ctx = with
		go func() {
			io.Copy(io.Discard, o.in)
			stop()
		}()
	}
	listener, err := net.Listen("tcp", o.web)
	if err != nil {
		if address, readErr := os.ReadFile(o.home.Path(addressFile)); readErr == nil && !o.noBrowser && answers(ctx, string(address)) {
			openBrowser(string(address)) // it is already running
			return nil
		}
		return fmt.Errorf("open your page (is Ownbook already running?): %w", err)
	}
	options := box.Options{Listen: o.listen, STUN: netinfo.DefaultSTUN}
	if program := tor.Find(); program != "" && !o.noTor {
		t, err := tor.Start(ctx, program, o.home.Path("tor"))
		if err != nil { // everything else still works
			fmt.Fprintf(o.out, "Running without Tor: %v\n", err)
		} else {
			defer t.Close()
			options.Onions = t
		}
	}
	people, err := house.Open(o.home.Path(""), options)
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	pageOptions := web.Options{HomeListen: o.homeListen}
	if o.system {
		if pageOptions.Machine, err = startMachine(o); err != nil {
			return errors.Join(err, people.Close(), listener.Close())
		}
		pageOptions.StoreFor = web.StoreIn(o.home.Path("backups"))
		o.noBrowser = true
	}
	page, err := web.New(people, listener.Addr(), pageOptions)
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	if err := page.DoorProblem(); err != nil {
		fmt.Fprintf(o.out, "Other computers at home can't connect: %v\n", err)
	}
	server := &http.Server{Handler: page, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		server.Close()
	}()
	fmt.Fprintf(o.out, "Ownbook is running. Your page is private to this computer:\n\n    %s\n\nPress Ctrl+C to stop.\n", page.URL())
	// The address holds the key to the page, so only this person may read it.
	// The folder isn't there yet when Ownbook runs for the first time.
	err = os.MkdirAll(o.home.Path(""), 0o700)
	if err == nil {
		err = store.Replace(o.home.Path(addressFile), []byte(page.URL()))
	}
	if err == nil {
		defer os.Remove(o.home.Path(addressFile))
	}
	if !o.noBrowser {
		openBrowser(page.URL())
	}
	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return errors.Join(err, page.Close())
}

const addressFile = "page-address"

// answers checks that an address still belongs to a running Ownbook.
func answers(ctx context.Context, address string) bool {
	if !strings.HasPrefix(address, "http://127.0.0.1:") {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return false
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode < 400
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

func startMachine(o options) (*machine.Machine, error) {
	computer, err := machine.ThisComputer()
	if err != nil {
		return nil, err
	}
	return machine.Start(o.home.Path(""), computer)
}

// preparedFolder is where the Ownbook system looks for it on the stick.
const preparedFolder = "ownbook-first-start"

func prepare(_ context.Context, o options) error {
	if o.to == "" {
		return errors.New("-to is required: the drive letter or folder of the USB stick")
	}
	code, err := homelink.Prepare(filepath.Join(o.to, preparedFolder))
	if err != nil {
		return err
	}
	fmt.Fprintf(o.out, "The stick is ready. Keep this code, and don't share it:\n\n%s\n\n", code)
	fmt.Fprintln(o.out, "Start the NAS from the stick. Then open Ownbook on this computer, choose")
	fmt.Fprintln(o.out, "\"Use my household's box\", and enter the code.")
	return nil
}
