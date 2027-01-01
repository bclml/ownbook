package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/flash"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/qr"
	"github.com/bclml/yourbook/src/slots"
	"github.com/bclml/yourbook/src/sponsor"
	"github.com/bclml/yourbook/src/store"
	"github.com/bclml/yourbook/src/update"
)

// These commands are for the YourBook system, for writing drives, and for making
// releases. People don't type them.
var ownCommands = map[string]func(ctx context.Context, args []string, in io.Reader, out io.Writer) error{
	"uninstall": uninstall, "first-start": firstStart, "screen": showScreen, "write-drive": writeDrive, "release-key": releaseKey, "release-sign": releaseSign, "sponsor-sign": sponsorSign,
}

const (
	seedFile = "ownbook-seed"
	codeFile = "first-code" // only until the code is used
	goodAt   = time.Minute  // a new system must run this long
)

// prepare fills in a stick that was written by another program.
func prepare(_ context.Context, o options) error {
	if o.to == "" {
		return errors.New("-to is required: the drive letter or folder of the USB stick")
	}
	code, files, err := homelink.PrepareFiles()
	if err != nil {
		return err
	}
	if err := (flash.Seed{Files: files}).Write(filepath.Join(o.to, seedFile)); err != nil {
		return err
	}
	fmt.Fprintf(o.out, "The stick is ready. Keep this code, and don't share it:\n\n%s\n\n", code)
	fmt.Fprintln(o.out, "Start the NAS from the stick. Then open YourBook on this computer, choose")
	fmt.Fprintln(o.out, "\"Use my household's box\", and enter the code.")
	return nil
}

// firstStart takes what was prepared, or makes a code to show on the screen.
func firstStart(_ context.Context, args []string, _ io.Reader, _ io.Writer) error {
	flags := flag.NewFlagSet("first-start", flag.ContinueOnError)
	from, to, wifi := flags.String("from", "", "the seed"), flags.String("to", "", "home folder"), flags.String("wifi", "", "where the Wi-Fi goes")
	if err := flags.Parse(args); err != nil {
		return err
	}
	seed, err := flash.Take(*from)
	if err != nil { // also if the file is missing or damaged
		code, err := homelink.Prepare(*to)
		if err != nil {
			return err
		}
		return store.Replace(filepath.Join(*to, codeFile), []byte(code))
	}
	if w := seed.WiFi; w != nil {
		settings := fmt.Sprintf("network={\n  ssid=\"%s\"\n  psk=\"%s\"\n}\n", w.Name, w.Password)
		if err := store.Replace(*wifi, []byte(settings)); err != nil {
			return err
		}
	}
	if err := seed.Unpack(*to); err != nil {
		return err
	}
	return flash.Used(*from)
}

// showScreen tells someone who connected a screen what to do.
func showScreen(ctx context.Context, _ []string, _ io.Reader, out io.Writer) error {
	const dir = "/srv/yourbook"
	last := ""
	for {
		var b strings.Builder
		b.WriteString("\033[2J\033[H\n  YourBook is running on this machine.\n\n")
		if at := addresses(); at != "" {
			fmt.Fprintf(&b, "  Its address at home: %s\n\n", at)
		} else {
			b.WriteString("  It is not connected to your network yet. Connect a cable.\n\n")
		}
		code, err := os.ReadFile(filepath.Join(dir, codeFile))
		switch {
		case err != nil:
			b.WriteString("  Open YourBook on your own computer to use it.\n")
		case !homelink.Unclaimed(dir):
			if err := os.Remove(filepath.Join(dir, codeFile)); err != nil {
				return err
			}
		default:
			b.WriteString("  On your own computer, start YourBook, choose \"Use my household's box\",\n  and scan this or type the code below it. It works once.\n\n")
			b.WriteString(blocks(string(code)))
			fmt.Fprintf(&b, "\n  %s\n", code)
		}
		if now := b.String(); now != last {
			last = now
			fmt.Fprint(out, now)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(5 * time.Second):
		}
	}
}

// blocks draws a code to scan with letters: two rows of it in each line.
func blocks(text string) string {
	dots, err := qr.Draw(text)
	if err != nil {
		return ""
	}
	dark := func(x, y int) bool { return y >= 0 && y < len(dots) && x >= 0 && x < len(dots) && dots[y][x] }
	var b strings.Builder
	for y := -2; y < len(dots)+2; y += 2 {
		b.WriteString("  ")
		for x := -2; x < len(dots)+2; x++ {
			// A screen is dark, so the light parts are what is drawn.
			b.WriteRune([]rune{'█', '▀', '▄', ' '}[pick(dark(x, y+1))+2*pick(dark(x, y))])
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func pick(yes bool) int {
	if yes {
		return 1
	}
	return 0
}

func addresses() string {
	all, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	out := []string{}
	for _, a := range all {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			out = append(out, n.IP.String())
		}
	}
	return strings.Join(out, ", ")
}

func writeDrive(ctx context.Context, args []string, _ io.Reader, _ io.Writer) error {
	if len(args) != 1 {
		return errors.New("use the page of YourBook to make a drive")
	}
	return flash.Work(ctx, args[0])
}

func releaseKey(_ context.Context, _ []string, _ io.Reader, out io.Writer) error {
	public, private, err := update.NewKey()
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Put this in src/update/update.go, as releaseKey:\n\n  %s\n\n", public)
	fmt.Fprintf(out, "Keep this one secret. Put it in the project's secrets as RELEASE_KEY, and on paper:\n\n  %s\n", private)
	return nil
}

// releaseSign reads the key from its input, so that it never is an argument
// that other programs can see.
func releaseSign(_ context.Context, args []string, in io.Reader, out io.Writer) error {
	flags := flag.NewFlagSet("release-sign", flag.ContinueOnError)
	version, notes := flags.String("version", "", "such as 1.2.3"), flags.String("notes", "", "what is new")
	with := flags.String("with", "", "an older list of the same version, to add files to")
	if err := flags.Parse(args); err != nil {
		return err
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	key, err := update.Key(line)
	if err != nil {
		return err
	}
	files, err := update.Describe(flags.Args())
	if err != nil {
		return err
	}
	if *with != "" { // the Android app is built and signed elsewhere, so it comes later
		old, err := update.ReadList(*with)
		if err != nil {
			return err
		}
		files = append(files, slices.DeleteFunc(old.Files, func(f update.File) bool {
			return slices.ContainsFunc(files, func(g update.File) bool { return g.For == f.For })
		})...)
		*version = old.Version
	}
	data, err := update.Seal(key, update.Release{Version: *version, Date: time.Now().UTC(), Notes: *notes, Files: files})
	if err != nil {
		return err
	}
	_, err = io.Copy(out, bytes.NewReader(data))
	return err
}

// sponsorSign signs the list of sponsors in a file, with the key from its input.
func sponsorSign(_ context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: yourbook sponsor-sign sponsors.json")
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	key, err := update.Key(line)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	var l sponsor.List
	if err := json.Unmarshal(data, &l); err != nil {
		return err
	}
	if err := l.Check(); err != nil {
		return err
	}
	l.Date = time.Now().UTC()
	if data, err = update.Sign(key, sponsor.Label, l); err != nil {
		return err
	}
	_, err = out.Write(data)
	return err
}

// works tells the start menu of the system that this version is fine.
func works(ctx context.Context, address string, out io.Writer) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(goodAt):
	}
	if !answers(ctx, address) {
		fmt.Fprintln(out, "The page does not answer.")
		return
	}
	if err := slots.Good(); err != nil {
		fmt.Fprintln(out, "Could not note that this system works:", err)
	}
}
