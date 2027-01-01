// Command yourbook runs a box, or backs up and restores folders by hand.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/bclml/yourbook/src/backup"
	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/homelink"
	"github.com/bclml/yourbook/src/house"
	"github.com/bclml/yourbook/src/identity"
)

const defaultListen = "[::]:4747"

const usage = `YourBook (early version: do not trust it with your only copy)

  yourbook run                                  start your box and open its page
                                               (also without a command)

Or use the backup by itself:
  yourbook setup    -name NAME -store DIR       create your identity and a backup store
  yourbook backup   -store DIR FOLDER...        back up one or more folders
  yourbook list     -store DIR                  list snapshots
  yourbook copy     -store DIR -to DIR          make or update a second copy
  yourbook check    -store DIR                  read everything and look for damage
  yourbook repair   -store DIR -from DIR        fix damage using the other copy
  yourbook restore  -store DIR -to DIR [-snapshot ID] [-path PATH]
  yourbook recover  -store DIR                  get your identity back with your password

For creators, on a server with its own web address:
  yourbook channel -domain DOMAIN               run a public video channel

Before changing the system of a NAS or another computer:
  yourbook old-disks                            keep an exact copy of its disks
  yourbook prepare  -to DIR                     get a USB stick with the YourBook system ready

The backup commands also accept -home DIR, the folder that holds your identity.
If several people share this box, add -person NAME.
`

type options struct {
	home                                  home.Home
	person                                string
	name, store, to, from, snapshot, path string
	listen, web, homeListen, copyIn       string
	noBrowser, noTor, system, withParent  bool
	container, quiet                      bool
	args                                  []string
	page                                  string // a web page to open
	in                                    io.Reader
	out                                   io.Writer
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	unseen := (len(os.Args) == 1 || os.Args[1] == "run" || os.Args[1] == "open" || os.Args[1] == "uninstall") && hideConsole()
	var err error
	instead := ""
	if unseen && len(os.Args) == 1 { // opened with a double click
		if instead, err = offerInstall(); err != nil {
			showProblem("YourBook couldn't be installed: " + err.Error() + ".")
		}
	}
	if instead != "" {
		err = startProgram(instead)
	} else {
		err = run(ctx, os.Args[1:], os.Stdin, os.Stdout)
	}
	if again.Load() { // only now everything of this one has ended, also Tor
		err = errors.Join(err, startAgain())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "yourbook:", err)
		if unseen {
			showProblem("YourBook stopped: " + err.Error())
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		args = []string{"run"} // opened with a double click
	}
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(out, usage)
		return nil
	}
	if args[0] == "old-disks" {
		return oldDisks(ctx, args[1:], in, out)
	}
	if args[0] == "channel" {
		return runChannel(ctx, args[1:], out)
	}
	if args[0] == "open" { // Windows hands over a web address
		if len(args) != 2 || !strings.HasPrefix(args[1], "https://") && !strings.HasPrefix(args[1], "http://") {
			return errors.New("open needs a web address")
		}
		h, err := home.At("")
		if err != nil {
			return err
		}
		return runBox(ctx, options{home: h, web: defaultWeb, listen: defaultListen, homeListen: homelink.DefaultListen, page: args[1], in: in, out: out})
	}
	if own, ok := ownCommands[args[0]]; ok {
		return own(ctx, args[1:], in, out)
	}
	commands := map[string]func(context.Context, options) error{
		"setup": setup, "backup": doBackup, "list": list, "copy": doCopy,
		"run": runBox, "prepare": prepare, "check": check, "repair": repair, "restore": restore, "recover": recoverIdentity,
	}
	command, ok := commands[args[0]]
	if !ok {
		return fmt.Errorf("unknown command %q; run \"yourbook help\"", args[0])
	}
	o := options{in: in, out: out}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	var dir string
	flags.StringVar(&dir, "home", "", "folder that holds your identity")
	flags.StringVar(&o.person, "person", "", "whose section to use, if several people share this box")
	flags.StringVar(&o.name, "name", "", "your name")
	flags.StringVar(&o.store, "store", "", "backup store folder")
	flags.StringVar(&o.to, "to", "", "destination folder")
	flags.StringVar(&o.from, "from", "", "other copy of the store")
	flags.StringVar(&o.snapshot, "snapshot", "", "snapshot ID")
	flags.StringVar(&o.path, "path", "", "file or folder inside the snapshot")
	flags.StringVar(&o.listen, "listen", defaultListen, "address for friends' boxes (run only)")
	flags.StringVar(&o.web, "web", defaultWeb, "address of your page (run only)")
	flags.StringVar(&o.copyIn, "copy-in", "", "folder for the copy of a box that this computer helps, instead of the drive with the most room (run only)")
	flags.StringVar(&o.homeListen, "home-listen", homelink.DefaultListen, "address for your other computers at home (run only)")
	flags.BoolVar(&o.noBrowser, "no-browser", false, "do not open your page (run only)")
	flags.BoolVar(&o.quiet, "quiet", false, "do not open your page, and show only the icon next to the clock (run only)")
	flags.BoolVar(&o.container, "container", false, "run without a screen: set up from another computer with the code it prints (run only)")
	flags.BoolVar(&o.system, "system", false, "this is the YourBook system for a NAS (run only)")
	flags.BoolVar(&o.withParent, "with-parent", false, "stop when the program that started this stops (run only)")
	flags.BoolVar(&o.noTor, "no-tor", false, "never use Tor to find friends (run only)")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	o.args = flags.Args()
	if o.store == "" && args[0] != "run" && args[0] != "prepare" {
		return errors.New("-store is required")
	}
	if len(o.args) > 0 && args[0] != "backup" {
		return fmt.Errorf("unexpected %q", o.args[0])
	}
	var err error
	if o.home, err = home.At(dir); err != nil {
		return err
	}
	if !o.home.Ready() && args[0] != "run" && args[0] != "prepare" && args[0] != "setup" && args[0] != "recover" {
		if err := o.signIn(); err != nil {
			return err
		}
	}
	return command(ctx, o)
}

// signIn opens the section of someone who set YourBook up on its page.
func (o *options) signIn() error {
	people, err := house.Open(o.home.Path(""), box.Options{Listen: defaultListen})
	if err != nil {
		return err
	}
	names := []string{}
	for _, p := range people.People() {
		if names = append(names, p.Name); o.person != "" && o.person != p.Name {
			continue
		}
		if o.person == "" && len(people.People()) > 1 {
			continue
		}
		fmt.Fprintf(o.out, "Password for %s (it will show as you type): ", p.Name)
		typed, err := bufio.NewReader(o.in).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		o.home, err = people.Unlock(p.ID, strings.TrimRight(typed, "\r\n"))
		return err
	}
	if len(names) == 0 {
		return errors.New("run setup or recover first")
	}
	return fmt.Errorf("choose whose backup with -person: %s", strings.Join(names, ", "))
}

func (o options) open(dir string) (*backup.Store, error) { return o.home.Open(dir) }

func setup(_ context.Context, o options) error {
	fmt.Fprint(o.out, "Choose a password, with at least 10 characters: ")
	typed, err := bufio.NewReader(o.in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if err := o.home.Setup(o.name, o.store, strings.TrimRight(typed, "\r\n")); err != nil {
		return err
	}
	fmt.Fprintln(o.out, "\nWith this password and any copy of the store, you can get everything back.")
	fmt.Fprintln(o.out, "Without it, losing this computer means losing your backups.")
	return nil
}

func doBackup(ctx context.Context, o options) error {
	if len(o.args) == 0 {
		return errors.New("name at least one folder to back up")
	}
	store, err := o.open(o.store)
	if err != nil {
		return err
	}
	var errs []error
	for _, folder := range o.args {
		snap, err := store.Backup(ctx, folder)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", folder, err))
			continue
		}
		fmt.Fprintf(o.out, "%s  %d files  %s\n", snap.ID, len(snap.Files), snap.Source)
		if err := o.report(snap.Problems); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", folder, err))
		}
	}
	return errors.Join(errs...)
}

func (o options) report(problems []backup.Problem) error {
	for _, p := range problems {
		fmt.Fprintf(o.out, "  problem: %s: %s\n", p.Path, p.Reason)
	}
	if len(problems) > 0 {
		return fmt.Errorf("finished with %d problem(s)", len(problems))
	}
	return nil
}

func list(_ context.Context, o options) error {
	store, err := o.open(o.store)
	if err != nil {
		return err
	}
	snaps, problems, err := store.Heads()
	if err != nil {
		return err
	}
	for _, s := range snaps {
		fmt.Fprintf(o.out, "%s  %d files  %s\n", s.ID, s.Files, s.Source)
	}
	return o.report(problems)
}

func doCopy(ctx context.Context, o options) error {
	if o.to == "" {
		return errors.New("-to is required")
	}
	store, err := o.open(o.store)
	if err != nil {
		return err
	}
	to, err := o.home.OpenOrCreate(o.to)
	if err != nil {
		return err
	}
	problems, err := store.CopyTo(ctx, to)
	if err != nil {
		return err
	}
	if err := o.report(problems); err != nil {
		return err
	}
	fmt.Fprintln(o.out, "The second copy is up to date. Keep it somewhere else.")
	return nil
}

func check(ctx context.Context, o options) error {
	store, err := o.open(o.store)
	if err != nil {
		return err
	}
	problems, err := store.Check(ctx)
	if err != nil {
		return err
	}
	if err := o.report(problems); err != nil {
		return err
	}
	fmt.Fprintln(o.out, "No damage found.")
	return nil
}

func repair(ctx context.Context, o options) error {
	if o.from == "" {
		return errors.New("-from is required")
	}
	store, err := o.open(o.store)
	if err != nil {
		return err
	}
	from, err := o.open(o.from)
	if err != nil {
		return err
	}
	problems, err := store.Repair(ctx, from)
	if err != nil {
		return err
	}
	if err := o.report(problems); err != nil {
		return err
	}
	fmt.Fprintln(o.out, "The store is complete and undamaged.")
	return nil
}

func restore(ctx context.Context, o options) error {
	if o.to == "" {
		return errors.New("-to is required")
	}
	store, err := o.open(o.store)
	if err != nil {
		return err
	}
	var snap backup.Snapshot
	if o.snapshot != "" {
		snap, err = store.Snapshot(o.snapshot)
	} else {
		snap, err = onlySource(store)
	}
	if err != nil {
		return err
	}
	n, problems, err := store.Restore(ctx, snap, o.path, o.to)
	fmt.Fprintf(o.out, "Restored %d files to %s\n", n, o.to)
	return errors.Join(err, o.report(problems))
}

// onlySource picks the newest snapshot, unless the store holds several folders
// and the choice would be a guess.
func onlySource(store *backup.Store) (backup.Snapshot, error) {
	snaps, problems, err := store.Heads()
	if err != nil {
		return backup.Snapshot{}, err
	}
	if len(snaps) == 0 {
		return backup.Snapshot{}, errors.New("there are no readable snapshots")
	}
	if len(problems) > 0 {
		return backup.Snapshot{}, errors.New("some snapshots are damaged; run list, then choose one with -snapshot")
	}
	newest := snaps[len(snaps)-1]
	for _, s := range snaps {
		if s.Source != newest.Source {
			return backup.Snapshot{}, errors.New("this store holds several folders; run list, then choose one with -snapshot")
		}
	}
	return store.Snapshot(newest.ID)
}

func recoverIdentity(_ context.Context, o options) error {
	in, lines := bufio.NewReader(o.in), [2]string{}
	id, err := (*identity.Identity)(nil), home.ErrOldBackup
	for i, question := range []string{"Password: ", "Recovery code, as this backup is from an older YourBook: "} {
		if !errors.Is(err, home.ErrOldBackup) {
			break
		}
		fmt.Fprint(o.out, question)
		typed, problem := in.ReadString('\n')
		if problem != nil && !errors.Is(problem, io.EOF) {
			return problem
		}
		lines[i] = strings.TrimRight(typed, "\r\n")
		id, err = o.home.Recover(o.store, lines[0], lines[1])
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(o.out, "\nWelcome back, %s. You can restore your files now.\n", id.Contact().Name())
	return nil
}
