package auth

import (
	"bytes"
	"testing"
)

func TestNewSessionIsRandomAndHashed(t *testing.T) {
	a, err := NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	b, _ := NewSession()
	if a.RawToken == b.RawToken {
		t.Fatalf("raw tokens must be unique")
	}
	if bytes.Equal(a.TokenHash, b.TokenHash) {
		t.Fatalf("token hashes must be unique")
	}
	if !bytes.Equal(HashToken(a.RawToken), a.TokenHash) {
		t.Fatalf("HashToken must reproduce stored hash")
	}
	if len(a.RawToken) < 40 || len(a.CSRFToken) != 64 {
		t.Fatalf("unexpected token lengths: raw=%d csrf=%d", len(a.RawToken), len(a.CSRFToken))
	}
}
