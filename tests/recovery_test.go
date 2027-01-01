//go:build attacktest

package tests

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bclml/yourbook/src/box"
	"github.com/bclml/yourbook/src/home"
	"github.com/bclml/yourbook/src/identity"
	"github.com/bclml/yourbook/src/recovery"
	"golang.org/x/crypto/argon2"
)

func TestIdentitySurvivesRecovery(t *testing.T) {
	before, err := identity.New("alice")
	if err != nil {
		t.Fatal(err)
	}
	secret, err := before.ExportPrivate()
	if err != nil {
		t.Fatal(err)
	}
	code, err := recovery.NewCode()
	if err != nil {
		t.Fatal(err)
	}
	backup, err := code.Seal(secret)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(backup, []byte("PRIVATE KEY")) {
		t.Fatal("backup is readable without the code")
	}

	// Retype the code badly: lower case, spaces, and letters for digits.
	typed := strings.NewReplacer("-", " ", "0", "o", "1", "l").Replace(strings.ToLower(code.String()))
	again, err := recovery.ParseCode(typed)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := again.Open(backup)
	if err != nil {
		t.Fatal(err)
	}
	after, err := identity.ImportPrivate(opened)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := before.Contact().Fingerprint()
	b, _ := after.Contact().Fingerprint()
	if a != b || before.Contact().Range() != after.Contact().Range() {
		t.Fatal("friends would not recognise the recovered identity")
	}
	if _, err := after.IssueDevice(2); err != nil {
		t.Fatalf("recovered identity cannot sign a new device: %v", err)
	}
}

func TestRecoveryRejectsWrongInput(t *testing.T) {
	code, _ := recovery.NewCode()
	other, _ := recovery.NewCode()
	backup, err := code.Seal([]byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Open(backup); !errors.Is(err, recovery.ErrCannotOpen) {
		t.Fatalf("another code: %v", err)
	}
	for i := range backup {
		damaged := bytes.Clone(backup)
		damaged[i] ^= 1
		if _, err := code.Open(damaged); err == nil {
			t.Fatalf("damage at byte %d was not noticed", i)
		}
		if _, err := code.Open(backup[:i]); err == nil {
			t.Fatalf("backup cut to %d bytes was accepted", i)
		}
	}
	printed := code.String()
	swapped := "A" + printed[1:]
	if printed[0] == 'A' {
		swapped = "B" + printed[1:]
	}
	for _, bad := range []string{"", "hello", swapped, printed[:len(printed)-1], printed + "0"} {
		if _, err := recovery.ParseCode(bad); !errors.Is(err, recovery.ErrMistyped) {
			t.Errorf("code %q: %v", bad, err)
		}
	}
}

// Accounts from before version 0.1.6 had a recovery code on paper, and locked
// only the identity with the password.
func TestOlderRecoveryCodeStillWorks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	first := openHouse(t, in("one"))
	id := must(first.Add("Ann", in("store"), "ann's password", ""))
	open := must(first.Unlock(id, "ann's password"))
	secret := must(must(open.Identity()).ExportPrivate())
	code := must(recovery.NewCode())
	sealed := filepath.Join(in("store"), "recovery.sealed")
	check(t, os.WriteFile(sealed, must(code.Seal(secret)), 0o600))

	second := openHouse(t, in("two"))
	if _, err := second.Import(in("store"), "a new password", "", ""); !errors.Is(err, home.ErrOldBackup) {
		t.Fatal(err)
	}
	if _, err := second.Import(in("store"), "a new password", must(recovery.NewCode()).String(), ""); !errors.Is(err, recovery.ErrCannotOpen) {
		t.Fatal(err)
	}
	now := must(second.Import(in("store"), "a new password", code.String(), ""))
	check(t, second.SignIn(now, "a new password"))
	b := must(second.Box(now))
	check(t, b.SetPlan(box.BackupPlan{Store: in("store")}))
	check(t, b.BackUp(t.Context())) // from here on, the password is enough
	must(openHouse(t, in("three")).Import(in("store"), "a new password", "", ""))

	// The old kind of locked identity becomes the new kind at the next sign-in.
	salt := []byte("0123456789abcdef")
	block := must(aes.NewCipher(argon2.IDKey([]byte("ann's password"), salt, 3, 64<<10, 4, 32)))
	old := []byte("OWNBOOK-PASSWORD-1\n")
	locked := must(cipher.NewGCMWithRandomNonce(block)).Seal(append(bytes.Clone(old), salt...), nil, secret, old)
	check(t, os.WriteFile(open.Path("identity.locked"), locked, 0o600))
	if first.SignIn(id, "a wrong password") == nil {
		t.Fatal("a wrong password opened it")
	}
	check(t, first.SignIn(id, "ann's password"))
	if data := must(os.ReadFile(open.Path("identity.locked"))); bytes.HasPrefix(data, old) {
		t.Error("still the old kind")
	}
	must(open.ReplacementKey("ann's password"))
}

func TestIdentityRejectsMixedKey(t *testing.T) {
	a, _ := identity.New("a")
	b, _ := identity.New("b")
	pa, _ := a.ExportPrivate()
	pb, _ := b.ExportPrivate()
	marker := []byte("-----BEGIN NEBULA ED25519 PRIVATE KEY")
	mixed := append(bytes.Clone(pa[:bytes.Index(pa, marker)]), pb[bytes.Index(pb, marker):]...)
	if _, err := identity.ImportPrivate(mixed); err == nil {
		t.Fatal("accepted a key that belongs to someone else")
	}
}
