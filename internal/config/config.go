package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

const (
	// .env.example 里的占位符如果被原样带进部署，SECRET_KEY 会通过长度检查，
	// 初始化令牌也会变成公开值：两者都必须被显式拒绝。
	secretKeyPlaceholderPrefix    = "replace-with-"
	bootstrapTokenPlaceholder     = "replace-with-one-time-token"
	secretKeyPlaceholderHint      = `generate one with "openssl rand -base64 32"`
	bootstrapTokenPlaceholderHint = `generate a one-time token with "openssl rand -hex 32"`
)

type Config struct {
	AppEnv                 string
	HTTPAddr               string
	PublicBaseURL          string
	PublicHost             string
	DatabaseURL            string
	SecretKey              []byte
	AdminBootstrapToken    string
	CheckerDir             string
	PortRangeStart         int
	PortRangeEnd           int
	WorkerConcurrency      int
	GameboxConcurrency     int
	GameboxRuntime         string
	CheckWorkerConcurrency int
	SettleTimeoutSeconds   int
	LogLevel               string
	Timezone               string
	UploadDir              string
	CookieSecure           bool
	TrustProxy             bool
}

func Load() (Config, error) {
	c := Config{
		AppEnv:              env("APP_ENV", "development"),
		HTTPAddr:            env("HTTP_ADDR", ":8080"),
		PublicBaseURL:       strings.TrimRight(env("PUBLIC_BASE_URL", "http://localhost:5173"), "/"),
		PublicHost:          env("PUBLIC_HOST", ""),
		DatabaseURL:         env("DATABASE_URL", ""),
		SecretKey:           []byte(env("SECRET_KEY", "")),
		AdminBootstrapToken: env("ADMIN_BOOTSTRAP_TOKEN", ""),
		CheckerDir:          env("CHECKER_DIR", "./checkers"),
		GameboxRuntime:      env("GAMEBOX_RUNTIME", "docker"),
		LogLevel:            env("LOG_LEVEL", "info"),
		Timezone:            env("TZ", "Asia/Shanghai"),
		UploadDir:           env("UPLOAD_DIR", "./data/uploads"),
	}
	var errs []error

	if c.AppEnv != "development" && c.AppEnv != "production" {
		errs = append(errs, fmt.Errorf("APP_ENV must be development or production"))
	}
	if len(c.SecretKey) < 32 {
		errs = append(errs, fmt.Errorf("SECRET_KEY must be at least 32 bytes"))
	}
	if strings.HasPrefix(string(c.SecretKey), secretKeyPlaceholderPrefix) {
		errs = append(errs, fmt.Errorf("SECRET_KEY must not use the .env.example placeholder; %s", secretKeyPlaceholderHint))
	}
	if c.AdminBootstrapToken == bootstrapTokenPlaceholder {
		errs = append(errs, fmt.Errorf("ADMIN_BOOTSTRAP_TOKEN must not use the .env.example placeholder %q; %s",
			bootstrapTokenPlaceholder, bootstrapTokenPlaceholderHint))
	}
	if c.DatabaseURL == "" {
		errs = append(errs, fmt.Errorf("DATABASE_URL is required"))
	}
	if u, err := url.Parse(c.PublicBaseURL); err != nil || u.Scheme == "" || u.Host == "" {
		errs = append(errs, fmt.Errorf("PUBLIC_BASE_URL must be an absolute URL"))
	}

	var err error
	c.PortRangeStart, err = intEnv("PORT_RANGE_START", 20000)
	if err != nil {
		errs = append(errs, err)
	}
	c.PortRangeEnd, err = intEnv("PORT_RANGE_END", 30000)
	if err != nil {
		errs = append(errs, err)
	}
	if c.PortRangeStart < 1024 || c.PortRangeEnd > 65535 || c.PortRangeStart >= c.PortRangeEnd {
		errs = append(errs, fmt.Errorf("PORT_RANGE_START/PORT_RANGE_END must satisfy 1024 <= start < end <= 65535"))
	}
	c.WorkerConcurrency, err = intEnv("WORKER_CONCURRENCY", 4)
	if err != nil {
		errs = append(errs, err)
	}
	c.GameboxConcurrency, err = intEnv("GAMEBOX_CONCURRENCY", 4)
	if err != nil {
		errs = append(errs, err)
	}
	if c.WorkerConcurrency < 1 || c.WorkerConcurrency > 32 {
		errs = append(errs, fmt.Errorf("WORKER_CONCURRENCY must be between 1 and 32"))
	}
	if c.GameboxConcurrency < 1 || c.GameboxConcurrency > 32 {
		errs = append(errs, fmt.Errorf("GAMEBOX_CONCURRENCY must be between 1 and 32"))
	}
	if c.GameboxRuntime != "docker" && c.GameboxRuntime != "fake" {
		errs = append(errs, fmt.Errorf("GAMEBOX_RUNTIME must be docker or fake"))
	}
	c.CheckWorkerConcurrency, err = intEnv("CHECK_WORKER_CONCURRENCY", 16)
	if err != nil {
		errs = append(errs, err)
	}
	if c.CheckWorkerConcurrency < 1 || c.CheckWorkerConcurrency > 64 {
		errs = append(errs, fmt.Errorf("CHECK_WORKER_CONCURRENCY must be between 1 and 64"))
	}
	c.SettleTimeoutSeconds, err = intEnv("SETTLE_TIMEOUT_SECONDS", 60)
	if err != nil {
		errs = append(errs, err)
	}
	if c.SettleTimeoutSeconds < 5 || c.SettleTimeoutSeconds > 600 {
		errs = append(errs, fmt.Errorf("SETTLE_TIMEOUT_SECONDS must be between 5 and 600"))
	}
	c.CookieSecure = c.AppEnv == "production"
	if _, ok := os.LookupEnv("COOKIE_SECURE"); ok {
		c.CookieSecure, err = boolEnv("COOKIE_SECURE", c.CookieSecure)
		if err != nil {
			errs = append(errs, err)
		}
	}
	c.TrustProxy, err = boolEnv("TRUST_PROXY", false)
	if err != nil {
		errs = append(errs, err)
	}

	return c, errors.Join(errs...)
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func intEnv(key string, def int) (int, error) {
	raw := env(key, "")
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return n, nil
}

func boolEnv(key string, def bool) (bool, error) {
	raw := env(key, "")
	if raw == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be a boolean: %w", key, err)
	}
	return b, nil
}
