// Command ownbook backs up folders to encrypted stores and restores them.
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
	"path/filepath"
	"strings"

	"github.com/bclml/ownbook/src/backup"
	"github.com/bclml/ownbook/src/identity"
	"github.com/bclml/ownbook/src/recovery"
)

const usage = `Ownbook backup (early version: do not trust it with your only copy)

  ownbook setup    -name NAME -store DIR       create your identity and a backup store
  ownbook backup   -store DIR FOLDER...        back up one or more folders
  ownbook list     -store DIR                  list snapshots
  ownbook copy     -store DIR -to DIR          make or update a second copy
  ownbook check    -store DIR                  read everything and look for damage
  ownbook repair   -store DIR -from DIR        fix damage using the other copy
  ownbook restore  -store DIR -to DIR [-snapshot ID] [-path PATH]
  ownbook recover  -store DIR                  get your identity back with the printed code

Every command also accepts -home DIR, the folder that holds your identity.
`

type options struct {
	home, name, store, to, from, snapshot, path string
	args                                        []string
	in                                          io.Reader
	out                                         io.Writer
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ownbook:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(out, usage)
		return nil
	}
	commands := map[string]func(context.Context, options) error{
		"setup": setup, "backup": doBackup, "list": list, "copy": doCopy,
		"check": check, "repair": repair, "restore": restore, "recover": recoverIdentity,
	}
	command, ok := commands[args[0]]
	if !ok {
		return fmt.Errorf("unknown command %q; run \"ownbook help\"", args[0])
	}
	o := options{in: in, out: out}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.StringVar(&o.home, "home", "", "folder that holds your identity")
	flags.StringVar(&o.name, "name", "", "your name")
	flags.StringVar(&o.store, "store", "", "backup store folder")
	flags.StringVar(&o.to, "to", "", "destination folder")
	flags.StringVar(&o.from, "from", "", "other copy of the store")
	flags.StringVar(&o.snapshot, "snapshot", "", "snapshot ID")
	flags.StringVar(&o.path, "path", "", "file or folder inside the snapshot")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	o.args = flags.Args()
	if o.store == "" {
		return errors.New("-store is required")
	}
	if len(o.args) > 0 && args[0] != "backup" {
		return fmt.Errorf("unexpected %q", o.args[0])
	}
	if o.home == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		o.home = filepath.Join(config, "ownbook")
	}
	return command(ctx, o)
}

func (o options) identityFile() string { return filepath.Join(o.home, "identity.key") }

// saveIdentity never replaces an identity that is already there.
func (o options) saveIdentity(id *identity.Identity) error {
	data, err := id.ExportPrivate()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(o.home, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(o.identityFile(), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("save identity: %w", err)
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Sync(), f.Close())
}

func (o options) key() ([]byte, error) {
	data, err := os.ReadFile(o.identityFile())
	if err != nil {
		return nil, fmt.Errorf("no identity found; run setup or recover first: %w", err)
	}
	id, err := identity.ImportPrivate(data)
	if err != nil {
		return nil, err
	}
	return id.BackupKey()
}

func (o options) open(dir string) (*backup.Store, error) {
	key, err := o.key()
	if err != nil {
		return nil, err
	}
	return backup.Open(dir, key)
}

func setup(_ context.Context, o options) error {
	if _, err := os.Stat(o.identityFile()); err == nil {
		return fmt.Errorf("an identity already exists in %s", o.home)
	}
	id, err := identity.New(o.name)
	if err != nil {
		return err
	}
	key, err := id.BackupKey()
	if err != nil {
		return err
	}
	store, err := backup.Create(o.store, key)
	if err != nil {
		return err
	}
	secret, err := id.ExportPrivate()
	if err != nil {
		return err
	}
	code, err := recovery.NewCode()
	if err != nil {
		return err
	}
	sealed, err := code.Seal(secret)
	if err != nil {
		return err
	}
	if err := store.SaveRecovery(sealed); err != nil {
		return err
	}
	if err := o.saveIdentity(id); err != nil {
		return err
	}
	fmt.Fprintf(o.out, "Write this recovery code on paper. It is shown only once:\n\n    %s\n\n", code)
	fmt.Fprintln(o.out, "With this code and any copy of the store, you can get everything back.")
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
	snaps, problems, err := store.Snapshots()
	if err != nil {
		return err
	}
	for _, s := range snaps {
		fmt.Fprintf(o.out, "%s  %d files  %s\n", s.ID, len(s.Files), s.Source)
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
	key, err := o.key()
	if err != nil {
		return err
	}
	open := backup.Create
	if backup.Exists(o.to) {
		open = backup.Open
	}
	to, err := open(o.to, key)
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
	snaps, problems, err := store.Snapshots()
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
	return newest, nil
}

func recoverIdentity(_ context.Context, o options) error {
	sealed, err := backup.LoadRecovery(o.store)
	if err != nil {
		return err
	}
	fmt.Fprint(o.out, "Recovery code: ")
	typed, err := bufio.NewReader(o.in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	code, err := recovery.ParseCode(strings.TrimSpace(typed))
	if err != nil {
		return err
	}
	secret, err := code.Open(sealed)
	if err != nil {
		return err
	}
	id, err := identity.ImportPrivate(secret)
	if err != nil {
		return err
	}
	if err := o.saveIdentity(id); err != nil {
		return err
	}
	fmt.Fprintf(o.out, "\nWelcome back, %s. You can restore your files now.\n", id.Contact().Name())
	return nil
}
