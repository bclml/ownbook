package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/certs"
	"github.com/bclml/yourbook/src/channel"
	"github.com/bclml/yourbook/src/store"
)

// A public channel runs on a server with its own web address. It gets its HTTPS
// certificate by itself, for free, from Let's Encrypt. One server can hold
// several channels: the first at the address itself, others at /@name.

const channelUsage = `yourbook channel -domain DOMAIN [-dir DIR] [-also NAME,NAME] [-accept-terms]

Runs a public video channel on this server, at https://DOMAIN.
Several creators can share a server: -also anna,ben adds channels at
https://DOMAIN/@anna and https://DOMAIN/@ben, each with its own studio.

  -new-key NAME   make a new studio key for a channel ("main" for the first)
  -behind ADDR    serve plain HTTP at ADDR, such as 127.0.0.1:8080, for a web
                  server on this machine that already takes care of HTTPS
`

var slug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

func runChannel(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("channel", flag.ContinueOnError)
	flags.SetOutput(out)
	flags.Usage = func() { fmt.Fprint(out, channelUsage) }
	domain := flags.String("domain", "", "")
	dir := flags.String("dir", "yourbook-channel", "")
	also := flags.String("also", "", "")
	newKey := flags.String("new-key", "", "")
	behind := flags.String("behind", "", "")
	terms := flags.Bool("accept-terms", false, "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *domain == "" || strings.ContainsAny(*domain, "/: ") {
		return errors.New("-domain is required, such as -domain videos.example.com")
	}
	if *behind == "" && !*terms {
		return errors.New("certificates come from Let's Encrypt: read its terms at https://letsencrypt.org/repository/, then add -accept-terms")
	}
	if _, err := os.Stat("ownbook-channel"); err == nil && *dir == "yourbook-channel" {
		if _, err := os.Stat(*dir); err != nil {
			*dir = "ownbook-channel" // from before the name changed
		}
	}
	lock, err := serverLock(*dir)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	names := []string{"main"}
	for _, n := range strings.Split(*also, ",") {
		if n = strings.TrimSpace(n); n == "" {
			continue
		}
		if !slug.MatchString(n) || n == "main" {
			return fmt.Errorf("%q can't be a channel's name: use small letters, digits and -", n)
		}
		names = append(names, n)
	}
	for _, name := range names {
		path := ""
		if name != "main" {
			path = "/@" + name
		}
		c, err := channel.Open(filepath.Join(*dir, "channels", name), lock, "New channel", "https://"+*domain+path)
		if err != nil {
			return err
		}
		defer c.Close()
		if *newKey == name || !c.HasStudioKey() {
			key, err := c.NewStudioKey()
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "Studio of %s. Keep this link secret, it is shown only once:\n\n    https://%s%s/studio.html#key=%s\n\n", name, *domain, path, key)
		}
		mux.Handle(path+"/studio/", http.StripPrefix(path+"/studio", c.PublicStudio()))
		mux.Handle(path+"/", http.StripPrefix(path, c.Viewers()))
	}
	server := &http.Server{
		Handler: mux, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10,
	}
	go func() {
		<-ctx.Done()
		server.Close()
	}()
	fmt.Fprintf(out, "The channel is at https://%s. Press Ctrl+C to stop.\n", *domain)
	if *behind != "" {
		server.Addr = *behind
		return ended(server.ListenAndServe())
	}
	certificates, err := certs.Open(*domain, filepath.Join(*dir, "certificates"), func(err error) { fmt.Fprintln(out, err) })
	if err != nil {
		return err
	}
	server.TLSConfig = certificates.TLS()
	// Port 80 proves that the address is ours, and sends people to HTTPS.
	plain := &http.Server{Addr: ":80", Handler: certificates.Plain(), ReadHeaderTimeout: 10 * time.Second}
	defer plain.Close()
	go func() {
		if err := plain.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(out, "Port 80 can't be used: %v\n", err)
		}
	}()
	go certificates.Run(ctx)
	return ended(server.ListenAndServeTLS("", ""))
}

func ended(err error) error {
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// serverLock encrypts a channel's files. Its key is beside them, so this only
// protects copies made without the key.
func serverLock(dir string) (store.Lock, error) {
	path := filepath.Join(dir, "files.key")
	key, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		key = make([]byte, 32)
		rand.Read(key)
		if err = os.MkdirAll(dir, 0o700); err == nil {
			err = store.Replace(path, key)
		}
	}
	if err == nil && len(key) != 32 {
		err = errors.New("files.key is damaged")
	}
	return store.Lock{Key: key}, err
}
