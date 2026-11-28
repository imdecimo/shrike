package team

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestNewInviteCode(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 64; i++ {
		code, err := NewInviteCode()
		if err != nil {
			t.Fatalf("NewInviteCode: %v", err)
		}
		if len(code) != 16 {
			t.Fatalf("invite code %q length = %d, want 16", code, len(code))
		}
		if _, err := hex.DecodeString(code); err != nil {
			t.Fatalf("invite code %q is not hex: %v", code, err)
		}
		if seen[code] {
			t.Fatalf("duplicate invite code %q in 64 draws", code)
		}
		seen[code] = true
	}
}

func TestValidName(t *testing.T) {
	cases := []struct {
		name    string
		wantErr bool
	}{
		{"", true},
		{"a", true},
		{"ab", false},
		{"Blue Team", false},
		{"  Blue Team  ", false},
		{"  a  ", true},
		{strings.Repeat("a", 64), false},
		{strings.Repeat("a", 65), true},
		// Chinese names count characters, not bytes: 64 汉字 is 192 bytes but valid.
		{"蓝队", false},
		{strings.Repeat("队", 64), false},
		{strings.Repeat("队", 65), true},
	}
	for _, tc := range cases {
		err := ValidName(tc.name)
		if tc.wantErr && err == nil {
			t.Fatalf("ValidName(%q) = nil, want error", tc.name)
		}
		if !tc.wantErr && err != nil {
			t.Fatalf("ValidName(%q) = %v, want nil", tc.name, err)
		}
	}
}

func TestCredentialPassword(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 64; i++ {
		pw, err := CredentialPassword()
		if err != nil {
			t.Fatalf("CredentialPassword: %v", err)
		}
		if len(pw) != 16 {
			t.Fatalf("password %q length = %d, want 16", pw, len(pw))
		}
		if _, err := hex.DecodeString(pw); err != nil {
			t.Fatalf("password %q is not hex: %v", pw, err)
		}
		if seen[pw] {
			t.Fatalf("duplicate password %q in 64 draws", pw)
		}
		seen[pw] = true
	}
}

func TestValidUsername(t *testing.T) {
	cases := []struct {
		username string
		want     bool
	}{
		{"", false},
		{"ab", false},
		{"abc", true},
		{"Alice_01", true},
		{"a-b-c", true},
		{strings.Repeat("a", 32), true},
		{strings.Repeat("a", 33), false},
		{"has space", false},
		{"dot.name", false},
		{"用户名", false},
	}
	for _, tc := range cases {
		if got := ValidUsername(tc.username); got != tc.want {
			t.Fatalf("ValidUsername(%q) = %v, want %v", tc.username, got, tc.want)
		}
	}
}
