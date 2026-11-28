package config

import (
	"os"
	"testing"
)

func setEnv(t *testing.T, kv map[string]string) {
	t.Helper()
	for k, v := range kv {
		t.Setenv(k, v)
	}
}

func TestLoadValid(t *testing.T) {
	setEnv(t, map[string]string{
		"APP_ENV":          "development",
		"SECRET_KEY":       "0123456789abcdef0123456789abcdef",
		"DATABASE_URL":     "postgres://arena:arena@localhost:5432/arena?sslmode=disable",
		"PUBLIC_BASE_URL":  "http://localhost:5173",
		"PORT_RANGE_START": "20000",
		"PORT_RANGE_END":   "30000",
	})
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
	cases := map[string]map[string]string{
		"short secret": {"APP_ENV": "development", "SECRET_KEY": "short"},
		"bad url":      {"APP_ENV": "development", "SECRET_KEY": "0123456789abcdef0123456789abcdef", "PUBLIC_BASE_URL": ":::"},
		"bad port":     {"APP_ENV": "development", "SECRET_KEY": "0123456789abcdef0123456789abcdef", "PORT_RANGE_START": "30000", "PORT_RANGE_END": "20000"},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			os.Clearenv()
			setEnv(t, env)
			if _, err := Load(); err == nil {
				t.Fatalf("Load() expected error")
			}
		})
	}
}
