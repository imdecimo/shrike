package credential

import (
	"bytes"
	"strings"
	"testing"
)

var testSecret = []byte("0123456789abcdef0123456789abcdef")

func TestKeyringRoundTrip(t *testing.T) {
	k, err := NewKeyring(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	pw, err := GeneratePassword()
	if err != nil {
		t.Fatal(err)
	}
	if len(pw) != 24 {
		t.Fatalf("password len = %d", len(pw))
	}
	ct, err := k.Encrypt(pw)
	if err != nil {
		t.Fatal(err)
	}
	got, err := k.Decrypt(ct)
	if err != nil {
		t.Fatal(err)
	}
	if got != pw {
		t.Fatalf("got %q", got)
	}
	ct[0] ^= 1
	if _, err := k.Decrypt(ct); err == nil {
		t.Fatal("tampered ciphertext must fail")
	}
}

func TestGeneratePasswordIsUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		pw, err := GeneratePassword()
		if err != nil {
			t.Fatal(err)
		}
		if seen[pw] {
			t.Fatalf("repeated password %q", pw)
		}
		if strings.ContainsAny(pw, "+/=") {
			t.Fatalf("password %q is not URL-safe unpadded", pw)
		}
		seen[pw] = true
	}
}

func TestNewKeyringRejectsShortSecret(t *testing.T) {
	if _, err := NewKeyring([]byte("short")); err == nil {
		t.Fatal("short secret must fail")
	}
}

func TestDecryptRejectsOtherKeyAndShortInput(t *testing.T) {
	k, err := NewKeyring(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewKeyring([]byte("another-secret-another-secret-1234"))
	if err != nil {
		t.Fatal(err)
	}
	ct, err := k.Encrypt("password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Decrypt(ct); err == nil {
		t.Fatal("ciphertext must not decrypt under another key")
	}
	if _, err := k.Decrypt([]byte("short")); err == nil {
		t.Fatal("short ciphertext must fail")
	}
	if _, err := k.Decrypt(nil); err == nil {
		t.Fatal("empty ciphertext must fail")
	}
	if bytes.Contains(ct, []byte("password")) {
		t.Fatal("ciphertext contains plaintext")
	}
}
