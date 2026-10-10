package secret

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSealOpenRoundTrip(t *testing.T) {
	b, err := FromPassphrase("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	enc, err := b.Seal("app-password-äöü")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(enc, "app-password") || !strings.HasPrefix(enc, "v1:") {
		t.Errorf("not encrypted: %q", enc)
	}
	if got, err := b.Open(enc); err != nil || got != "app-password-äöü" {
		t.Errorf("got %q, %v", got, err)
	}
	enc2, _ := b.Seal("app-password-äöü")
	if enc == enc2 {
		t.Error("two encryptions of one value must differ (random nonce)")
	}
}

func TestEmptyStaysEmpty(t *testing.T) {
	b, _ := FromPassphrase("x")
	if enc, err := b.Seal(""); err != nil || enc != "" {
		t.Errorf("Seal(\"\") = %q, %v", enc, err)
	}
	if got, err := b.Open(""); err != nil || got != "" {
		t.Errorf("Open(\"\") = %q, %v", got, err)
	}
}

func TestOpenRejectsWrongKeyAndTampering(t *testing.T) {
	a, _ := FromPassphrase("one")
	b, _ := FromPassphrase("two")
	enc, _ := a.Seal("secret")
	if _, err := b.Open(enc); err == nil {
		t.Error("a different key must not decrypt")
	}
	tampered := enc[:len(enc)-3] + "AAA"
	if _, err := a.Open(tampered); err == nil {
		t.Error("a modified value must not decrypt")
	}
	for _, bad := range []string{"plain", "v1:!!!", "v1:AAAA"} {
		if _, err := a.Open(bad); err == nil {
			t.Errorf("Open(%q) should fail", bad)
		}
	}
}

func TestKeyFileIsCreatedPrivateAndReused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "docifier.key")
	b1, err := FromKeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("key file mode = %v, want 0600", info.Mode().Perm())
	}
	enc, _ := b1.Seal("secret")

	b2, err := FromKeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b2.Open(enc); err != nil || got != "secret" {
		t.Errorf("a second load of the same key file must decrypt: %q, %v", got, err)
	}

	os.WriteFile(path, []byte("not base64!!"), 0o600)
	if _, err := FromKeyFile(path); err == nil {
		t.Error("a damaged key file must be an error, not silently replaced")
	}
}
