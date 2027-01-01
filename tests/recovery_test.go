package tests

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/bclml/ownbook/src/identity"
	"github.com/bclml/ownbook/src/recovery"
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
