package auth

import (
	"strings"
	"testing"
)

func TestHashAndVerifyPassword(t *testing.T) {
	hash, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	ok, err := VerifyPassword(hash, "correct horse battery staple")
	if err != nil || !ok {
		t.Fatalf("VerifyPassword(correct) = %v, %v", ok, err)
	}
	ok, err = VerifyPassword(hash, "wrong password")
	if err != nil {
		t.Fatalf("VerifyPassword(wrong) error: %v", err)
	}
	if ok {
		t.Fatalf("VerifyPassword accepted wrong password")
	}
}

func TestHashPasswordUniqueSalt(t *testing.T) {
	a, _ := HashPassword("same password")
	b, _ := HashPassword("same password")
	if a == b {
		t.Fatalf("hashes must differ because of random salt")
	}
}

func TestVerifyMalformedHash(t *testing.T) {
	if _, err := VerifyPassword("not-a-hash", "x"); err == nil {
		t.Fatalf("expected error for malformed hash")
	}
}

func TestVerifyPasswordRejectsOutOfRangeParams(t *testing.T) {
	valid, err := HashPassword("secret")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	parts := strings.Split(valid, "$")
	if len(parts) != 6 {
		t.Fatalf("unexpected hash format: %q", valid)
	}
	withParams := func(params string) string {
		p := append([]string(nil), parts...)
		p[3] = params
		return strings.Join(p, "$")
	}
	withKey := func(key string) string {
		p := append([]string(nil), parts...)
		p[5] = key
		return strings.Join(p, "$")
	}

	cases := []struct {
		name string
		hash string
	}{
		{"zero_time", withParams("m=65536,t=0,p=2")},
		{"zero_threads", withParams("m=65536,t=3,p=0")},
		{"empty_key", withKey("")},
		{"zero_memory", withParams("m=0,t=3,p=2")},
		{"oversized_memory", withParams("m=4294967295,t=3,p=2")},
		{"oversized_time", withParams("m=65536,t=4294967295,p=2")},
		{"oversized_threads", withParams("m=65536,t=3,p=255")},
		{"memory_below_8x_threads", withParams("m=8,t=3,p=2")},
		{"short_key", withKey("AAAA")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("VerifyPassword panicked: %v", r)
				}
			}()
			ok, err := VerifyPassword(tc.hash, "secret")
			if err == nil {
				t.Fatalf("expected error for hash %q", tc.hash)
			}
			if ok {
				t.Fatalf("expected ok=false for hash %q", tc.hash)
			}
		})
	}

	ok, err := VerifyPassword(valid, "secret")
	if err != nil || !ok {
		t.Fatalf("valid hash must still verify: ok=%v err=%v", ok, err)
	}
}
