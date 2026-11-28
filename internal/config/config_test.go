package config

import (
	"strings"
	"testing"
)

func setEnv(t *testing.T, kv map[string]string) {
	t.Helper()
	for k, v := range kv {
		t.Setenv(k, v)
	}
}

func validEnv() map[string]string {
	return map[string]string{
		"APP_ENV":          "development",
		"SECRET_KEY":       "0123456789abcdef0123456789abcdef",
		"DATABASE_URL":     "postgres://arena:arena@localhost:5432/arena?sslmode=disable",
		"PUBLIC_BASE_URL":  "http://localhost:5173",
		"PORT_RANGE_START": "20000",
		"PORT_RANGE_END":   "30000",
	}
}

func TestLoadValid(t *testing.T) {
	setEnv(t, validEnv())
	c, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.CookieSecure {
		t.Fatalf("development cookie must not be secure")
	}
	if c.PortRangeStart != 20000 || c.PortRangeEnd != 30000 {
		t.Fatalf("unexpected port range: %d-%d", c.PortRangeStart, c.PortRangeEnd)
	}
}

func TestLoadProductionCookieSecure(t *testing.T) {
	setEnv(t, map[string]string{
		"APP_ENV":         "production",
		"SECRET_KEY":      "0123456789abcdef0123456789abcdef",
		"DATABASE_URL":    "postgres://arena:arena@localhost:5432/arena?sslmode=disable",
		"PUBLIC_BASE_URL": "https://ctf.example.com",
	})
	c, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !c.CookieSecure {
		t.Fatalf("production cookie must be secure")
	}
}

func TestLoadRejectsBadInput(t *testing.T) {
	cases := map[string]struct {
		override map[string]string
		want     string
	}{
		"short secret":   {map[string]string{"SECRET_KEY": "short"}, "SECRET_KEY"},
		"bad url":        {map[string]string{"PUBLIC_BASE_URL": ":::"}, "PUBLIC_BASE_URL"},
		"relative url":   {map[string]string{"PUBLIC_BASE_URL": "/api"}, "PUBLIC_BASE_URL"},
		"bad port":       {map[string]string{"PORT_RANGE_START": "30000", "PORT_RANGE_END": "20000"}, "PORT_RANGE"},
		"bad port int":   {map[string]string{"PORT_RANGE_END": "not-a-number"}, "PORT_RANGE_END must be an integer"},
		"bad trust px":   {map[string]string{"TRUST_PROXY": "maybe"}, "TRUST_PROXY"},
		"bad app env":    {map[string]string{"APP_ENV": "staging"}, "APP_ENV"},
		"missing db url": {map[string]string{"DATABASE_URL": ""}, "DATABASE_URL"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			env := validEnv()
			for k, v := range tc.override {
				env[k] = v
			}
			setEnv(t, env)
			_, err := Load()
			if err == nil {
				t.Fatalf("Load() expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load() error = %v, want substring %q", err, tc.want)
			}
		})
	}
}
