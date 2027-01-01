package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bclml/yourbook/src/awake"
	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/browser"
	"github.com/bclml/yourbook/src/flash"
	"github.com/bclml/yourbook/src/hardware"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/house"
	"github.com/bclml/yourbook/src/machine"
	"github.com/bclml/yourbook/src/near"
	"github.com/bclml/yourbook/src/netinfo"
	"github.com/bclml/yourbook/src/slots"
	"github.com/bclml/yourbook/src/sponsor"
	"github.com/bclml/yourbook/src/startup"
	"github.com/bclml/yourbook/src/store"
	"github.com/bclml/yourbook/src/tor"
	"github.com/bclml/yourbook/src/tray"
	"github.com/bclml/yourbook/src/update"
	"github.com/bclml/yourbook/src/web"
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
			shown, other := showRunning(ctx, string(address), o.page)
			if shown {
				return nil
			}
			if other || !browser.HasOwn() {
				openBrowser(string(address))
				return nil
			}
			if listener, err = takeOver(ctx, o.web); listener == nil {
				return err // or the person would rather not
			}
		} else {
			return fmt.Errorf("open your page (is YourBook already running?): %w", err)
		}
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
	ctx, leave := context.WithCancel(ctx)
	defer leave()
	about := tools(o, leave)
	go about.Watch.Run(ctx)
	go about.Update.Run(ctx)
	go about.Sponsors.Run(ctx)
	options.Wait = about.Watch.Wait
	defer about.Awake.Close()
	options.Ready = about.Watch.Ready
	if host, _, err := net.SplitHostPort(o.listen); err == nil && (host == "" || host == "0.0.0.0" || host == "::") {
		if options.Near, err = near.Open(netip.AddrPortFrom(netip.IPv4Unspecified(), near.Port), options.Logger); err != nil {
			fmt.Fprintf(o.out, "Can't look for friends nearby: %v\n", err) // everything else still works
		} else {
			defer options.Near.Close()
		}
	}
	people, err := house.Open(o.home.Path(""), options)
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	pageOptions := web.Options{HomeListen: o.homeListen, Tools: about, CopyIn: o.copyIn}
	if o.system {
		if pageOptions.Machine, err = startMachine(o); err != nil {
			return errors.Join(err, people.Close(), listener.Close())
		}
		pageOptions.StoreFor = web.StoreIn(o.home.Path("backups"))
		o.noBrowser = true
	}
	if o.container {
		if err := showFirstCode(o); err != nil {
			return errors.Join(err, people.Close(), listener.Close())
		}
		pageOptions.Headless, pageOptions.StoreFor, o.noBrowser = true, web.StoreIn(o.home.Path("backups")), true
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
	fmt.Fprintf(o.out, "YourBook is running. Your page is private to this computer:\n\n    %s\n\nPress Ctrl+C to stop.\n", page.URL())
	// The address holds the key to the page, so only this person may read it.
	// The folder isn't there yet when YourBook runs for the first time.
	err = os.MkdirAll(o.home.Path(""), 0o700)
	if err == nil {
		err = store.Replace(o.home.Path(addressFile), []byte(page.URL()))
	}
	if err == nil {
		defer os.Remove(o.home.Path(addressFile))
	}
	open := func() {
		if !page.PrefersWindow() {
			openBrowser(page.URL())
			return
		}
		err := page.OpenWindow(ctx, "")
		if err == nil && o.page != "" {
			err = page.OpenWindow(ctx, o.page)
			o.page = "" // only the first time
		}
		if err != nil {
			fmt.Fprintf(o.out, "The window didn't open: %v\n", err)
			showProblem("YourBook's window didn't open: " + err.Error() + ".")
		}
	}
	if !o.noBrowser {
		if !o.quiet {
			go open() // it needs the page, which is served below
		}
		go tray.Show(ctx, open, func() {
			if err := startup.ChooseBrowser(); err != nil {
				showProblem("That didn't work: " + err.Error() + ".")
			}
		}, leave)
	}
	if o.system {
		go works(ctx, page.URL(), o.out)
	}
	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return errors.Join(err, page.Close())
}

// again is set when YourBook stops only to start again, as a new version.
var again atomic.Bool

func startAgain() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return exec.Command(self, os.Args[1:]...).Start()
}

// tools are about this computer. Stop ends the program.
func tools(o options, stop func()) web.Tools {
	dir := o.home.Path("")
	t := web.Tools{Watch: hardware.New(dir), Maker: flash.NewMaker(dir), Sponsors: sponsor.New(dir)}
	if o.system {
		t.Slot, t.Watch.Lights = slots.Running(), true
		t.Update = update.New(dir, "system/"+runtime.GOARCH, slots.Install)
		t.Restart = slots.Restart
		return t
	}
	if o.container {
		t.Update = update.New(dir, update.Program(), nil) // a new image brings the new version
		t.Restart = func() error { time.AfterFunc(time.Second, stop); return nil }
		return t
	}
	t.Update = update.New(dir, update.Program(), update.ReplaceProgram)
	if runtime.GOOS == "android" {
		// Only Android can replace an app, so this leaves the new one where the
		// app finds it, see Installer.java. One left from before is in use now.
		fresh := filepath.Join(dir, "new-app.apk")
		_ = os.Remove(fresh)
		t.Update = update.New(dir, "app/android", func(_ context.Context, path, _ string) error {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return store.Replace(fresh, data)
		})
		return t
	}
	t.Awake = awake.New(dir)
	t.Restart = func() error {
		again.Store(true)
		time.AfterFunc(time.Second, stop) // the page gets its answer first
		return nil
	}
	return t
}

const addressFile = "page-address"

// answers checks that an address still belongs to a running YourBook.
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

// showFirstCode prints the code for the first computer, until it is used.
func showFirstCode(o options) error {
	file := o.home.Path(codeFile)
	code, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		if _, err := os.Stat(o.home.Path("computer.key")); err == nil {
			return nil // it was used
		}
		if err := os.MkdirAll(o.home.Path(""), 0o700); err != nil {
			return err
		}
		text, err := homelink.Prepare(o.home.Path(""))
		if err != nil {
			return err
		}
		code = []byte(text)
		err = store.Replace(file, code)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if !homelink.Unclaimed(o.home.Path("")) {
		return os.Remove(file)
	}
	fmt.Fprintf(o.out, "On your own computer, open YourBook, choose \"Use my household's box\", and enter this code. It works once:\n\n%s\n\n", code)
	return nil
}

func startMachine(o options) (*machine.Machine, error) {
	computer, err := machine.ThisComputer()
	if err != nil {
		return nil, err
	}
	return machine.Start(o.home.Path(""), computer)
}
