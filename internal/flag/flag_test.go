package flag

import (
	"bytes"
	"testing"
)

func testKeyring(t *testing.T) *Keyring {
	t.Helper()
	kr, err := NewKeyring([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	return kr
}

func TestGenerateFormatHashAndDecrypt(t *testing.T) {
	kr := testKeyring(t)
	g := kr.Generator("flag")
	plain, hash, ciphertext, err := g.Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if !Match(plain, "flag") {
		t.Fatalf("plain = %q, not flag{32hex}", plain)
	}
	if len(plain) != len("flag{")+32+1 {
		t.Fatalf("plain length = %d", len(plain))
	}
	if !bytes.Equal(hash, Hash(plain)) {
		t.Fatalf("hash mismatch")
	}
	if bytes.Contains(ciphertext, []byte(plain)) {
		t.Fatalf("ciphertext contains plaintext")
	}
	got, err := g.Decrypt(ciphertext)
	if err != nil || got != plain {
		t.Fatalf("Decrypt = %q, %v; want %q", got, err, plain)
	}
}

func TestGenerateIsRandom(t *testing.T) {
	g := testKeyring(t).Generator("flag")
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		plain, _, _, err := g.Generate()
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if seen[plain] {
			t.Fatalf("duplicate flag %q", plain)
		}
		seen[plain] = true
	}
}

func TestDecryptWithWrongKeyFails(t *testing.T) {
	g := testKeyring(t).Generator("flag")
	_, _, ciphertext, err := g.Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	other, err := NewKeyring([]byte("ffffffffffffffffffffffffffffffff"))
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	if _, err := other.Generator("flag").Decrypt(ciphertext); err == nil {
		t.Fatalf("wrong key should fail")
	}
}

func TestKeyringRejectsShortSecret(t *testing.T) {
	if _, err := NewKeyring([]byte("short")); err == nil {
		t.Fatalf("short secret accepted")
	}
}

func TestNormalizeAndMatch(t *testing.T) {
	if got := Normalize("  flag{00112233445566778899aabbccddeeff}\n"); got != "flag{00112233445566778899aabbccddeeff}" {
		t.Fatalf("Normalize = %q", got)
	}
	if !Match("flag{00112233445566778899aabbccddeeff}", "flag") {
		t.Fatalf("valid flag rejected")
	}
	for _, bad := range []string{
		"flag{0011}", "FLAG{00112233445566778899aabbccddeeff}",
		"flag{00112233445566778899AABBCCDDEEFF}",
		"flag{00112233445566778899aabbccddeefg}", "flag00112233445566778899aabbccddeeff",
	} {
		if Match(bad, "flag") {
			t.Fatalf("invalid flag accepted: %q", bad)
		}
	}
}

func TestHashIsSHA256(t *testing.T) {
	h := Hash("flag{00112233445566778899aabbccddeeff}")
	if len(h) != 32 {
		t.Fatalf("hash length = %d", len(h))
	}
	if !bytes.Equal(h, Hash("flag{00112233445566778899aabbccddeeff}")) {
		t.Fatalf("hash not deterministic")
	}
}
