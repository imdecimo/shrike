# AWD Arena M0 基础与认证 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 建立可部署、可测试的平台骨架，完成账号、会话、RBAC、初始化引导与登录界面，作为后续赛事与 AWD 功能的基座。

**Architecture:** 单 Go 进程（chi + pgx + sqlc + golang-migrate）提供 REST API，并内嵌 React SPA；PostgreSQL 持久化；Docker Compose 交付。M0 不含赛事、靶机与容器编排。

**Tech Stack:** Go 1.23+、chi v5、pgx v5、sqlc、golang-migrate、argon2id、React 19、TypeScript（strict）、Vite、Tailwind CSS 4、TanStack Router/Query、shadcn/ui、Vitest、PostgreSQL 16、Docker Compose、Caddy。

**Spec:** `docs/superpowers/specs/2026-11-28-awd-arena-design.md`

## Plan Series

| 计划 | 覆盖里程碑 | 交付 |
|---|---|---|
| **本计划** | M0 | 部署骨架 + 账号/会话/RBAC + 登录界面 + CI |
| 后续计划 2 | M1 + M2 | 赛事/队伍/靶机配置 + Docker 编排与预检 |
| 后续计划 3 | M3 | 回合引擎、Checker、Flag、计分、提交、排行榜 |
| 后续计划 4 | M4 + M5 + M6 | 实时、大屏、选手端、安全加固、压测、验收 |

后续计划在上一计划验收通过后编写，避免一份计划同时猜测多个阶段的接口。

## Global Constraints

- Go 1.23+、Node 22+、pnpm 9+、PostgreSQL 16、Docker 24+。
- Module path：`github.com/decimo/awd-arena`；仓库根目录：`/home/decimo/awd_platform/arena`。
- 数据库时间一律 UTC；API 时间戳 RFC3339；展示时区由 `TZ` 配置（默认 `Asia/Shanghai`）。
- 密码至少 10 字符；用户名 3–32 字符，匹配 `^[A-Za-z0-9_-]+$`，数据库用 `citext` 做大小写不敏感唯一。
- 会话 Cookie 名 `awd_session`：HttpOnly、SameSite=Lax、`APP_ENV=production` 时 Secure、TTL 7 天。
- 所有非 GET/HEAD/OPTIONS 请求：浏览器携带 `Origin` 时，必须与请求 Host 或 `PUBLIC_BASE_URL` 一致；已登录请求还必须带 `X-CSRF-Token`。
- 仅当 `TRUST_PROXY=true` 时才信任 `X-Forwarded-For`；默认 `false`。
- 所有状态变更（登录、初始化、用户管理、改密）写 `audit_logs`。
- 秘密只从环境变量读取；`.env` 不提交。
- Go 测试通过 `TEST_DATABASE_URL` 使用真实 PostgreSQL；未设置时相关测试 `t.Skip`。数据库测试共享同一个库，统一用 `go test -p 1 ./...` 串行执行包，避免互相清表。
- 一个任务一个 commit，消息使用 Conventional Commits。
- UI 文案中文；代码标识符英文。

## Review Focus

1. **会话失效路径**：过期、已登出、用户被禁用、用户被删除时，任何受保护接口都必须返回 401/403，不能放行。测试在 Task 5。
2. **并发初始化**：两个请求同时调用 `/api/setup` 时，只能创建一个平台管理员，另一个返回 409。测试在 Task 8。
3. **用户名大小写**：先注册 `Alice` 再注册 `alice` 必须 409，登录两者都应命中同一账号。测试在 Task 7。
4. **登录限流伪造**：默认配置下伪造 `X-Forwarded-For` 不能绕过按 IP 的登录限流。测试在 Task 6。
5. **SPA 回退边界**：未知前端路由返回 `index.html`，未知 `/api/*` 必须返回 JSON 404，静态资源不能错误回退成 HTML。测试在 Task 11。
6. **Cookie 安全属性**：生产环境 Cookie 必须带 Secure，开发环境允许 HTTP 调试。测试在 Task 1。

---

### Task 1: 仓库骨架、配置加载与健康检查

**Files:**
- Create: `go.mod`
- Create: `internal/config/config.go`
- Test: `internal/config/config_test.go`
- Create: `internal/httpapi/router.go`
- Create: `internal/httpapi/response.go`
- Test: `internal/httpapi/router_test.go`
- Create: `cmd/server/main.go`
- Create: `Makefile`
- Create: `.gitignore`
- Create: `.env.example`
- Create: `checkers/.gitkeep`

**Interfaces:**
- Consumes: 无
- Produces: `config.Load() (config.Config, error)`；`config.Config` 字段；`httpapi.New(httpapi.Deps) http.Handler`；`httpapi.Deps{Cfg config.Config, Logger *slog.Logger}`

- [ ] **Step 1: 初始化模块与目录**

```bash
cd /home/decimo/awd_platform/arena
go mod init github.com/decimo/awd-arena
go get github.com/go-chi/chi/v5@v5.1.0
mkdir -p cmd/server internal/config internal/httpapi
```

- [ ] **Step 2: 写配置加载的失败测试**

`internal/config/config_test.go`：

```go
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
```

- [ ] **Step 3: 运行测试确认失败**

Run: `go test ./internal/config -run TestLoad -v`
Expected: FAIL，提示 `Load` 未定义。

- [ ] **Step 4: 实现配置**

`internal/config/config.go`：

```go
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	AppEnv              string
	HTTPAddr            string
	PublicBaseURL       string
	DatabaseURL         string
	SecretKey           []byte
	AdminBootstrapToken string
	CheckerDir          string
	PortRangeStart      int
	PortRangeEnd        int
	LogLevel            string
	Timezone            string
	UploadDir           string
	CookieSecure        bool
	TrustProxy          bool
}

func Load() (Config, error) {
	c := Config{
		AppEnv:              env("APP_ENV", "development"),
		HTTPAddr:            env("HTTP_ADDR", ":8080"),
		PublicBaseURL:       strings.TrimRight(env("PUBLIC_BASE_URL", "http://localhost:5173"), "/"),
		DatabaseURL:         env("DATABASE_URL", ""),
		SecretKey:           []byte(env("SECRET_KEY", "")),
		AdminBootstrapToken: env("ADMIN_BOOTSTRAP_TOKEN", ""),
		CheckerDir:          env("CHECKER_DIR", "./checkers"),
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
	c.CookieSecure = c.AppEnv == "production"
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
```

- [ ] **Step 5: 运行配置测试确认通过**

Run: `go test ./internal/config -v`
Expected: PASS。

- [ ] **Step 6: 写健康检查的失败测试**

`internal/httpapi/router_test.go`：

```go
package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/decimo/awd-arena/internal/config"
)

func TestHealthz(t *testing.T) {
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}})
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); got != `{"status":"ok"}`+"\n" {
		t.Fatalf("body = %q", got)
	}
}
```

- [ ] **Step 7: 运行测试确认失败**

Run: `go test ./internal/httpapi -run TestHealthz -v`
Expected: FAIL，`New` 未定义。

- [ ] **Step 8: 实现路由与响应辅助**

`internal/httpapi/response.go`：

```go
package httpapi

import (
	"encoding/json"
	"net/http"
)

type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	var body errorBody
	body.Error.Code = code
	body.Error.Message = message
	writeJSON(w, status, body)
}
```

`internal/httpapi/router.go`：

```go
package httpapi

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/decimo/awd-arena/internal/config"
)

type Deps struct {
	Cfg    config.Config
	Logger *slog.Logger
}

func New(deps Deps) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	if deps.Cfg.TrustProxy {
		r.Use(middleware.RealIP)
	}
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(30 * time.Second))

	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	r.Route("/api", func(r chi.Router) {
		r.Get("/version", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]string{"version": "m0"})
		})
	})

	return r
}
```

- [ ] **Step 9: 运行测试确认通过**

Run: `go test ./internal/httpapi -v`
Expected: PASS。

- [ ] **Step 10: 写入口、Makefile 与示例环境**

`cmd/server/main.go`：

```go
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/decimo/awd-arena/internal/config"
	"github.com/decimo/awd-arena/internal/httpapi"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: parseLevel(cfg.LogLevel)}))
	slog.SetDefault(logger)

	handler := httpapi.New(httpapi.Deps{Cfg: cfg, Logger: logger})
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		logger.Info("http server started", "addr", cfg.HTTPAddr, "env", cfg.AppEnv)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server failed", "error", err)
			os.Exit(1)
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
	}
}

func parseLevel(raw string) slog.Level {
	switch raw {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
```

`Makefile`：

```makefile
.PHONY: dev api web test build lint

dev: api

api:
	go run ./cmd/server

web:
	pnpm -C web dev

test:
	go test ./...

build:
	pnpm -C web build
	go build -o bin/platform ./cmd/server

lint:
	golangci-lint run
```

`.gitignore`：

```gitignore
.env
/bin/
/data/
/web/node_modules/
/web/dist/
/internal/webui/dist/*
!/internal/webui/dist/.gitkeep
checkers/*
!checkers/.gitkeep
```

`.env.example`：

```bash
APP_ENV=development
HTTP_ADDR=:8080
PUBLIC_BASE_URL=http://localhost:5173
DATABASE_URL=postgres://arena:arena@localhost:5432/arena?sslmode=disable
SECRET_KEY=replace-with-at-least-32-random-bytes
ADMIN_BOOTSTRAP_TOKEN=replace-with-one-time-token
CHECKER_DIR=./checkers
UPLOAD_DIR=./data/uploads
PORT_RANGE_START=20000
PORT_RANGE_END=30000
LOG_LEVEL=info
TZ=Asia/Shanghai
TRUST_PROXY=false
```

- [ ] **Step 11: 构建并提交**

Run:

```bash
mkdir -p checkers && touch checkers/.gitkeep
go build ./...
go test ./...
git add go.mod go.sum internal/config internal/httpapi cmd Makefile .gitignore .env.example checkers/.gitkeep
git commit -m "feat: add server skeleton, config loading, and health check"
```

Expected: 构建成功，测试 PASS。

---

### Task 2: 数据库迁移、连接池与开发用 Compose

**Files:**
- Create: `internal/store/store.go`
- Create: `internal/store/migrations/000001_init.up.sql`
- Create: `internal/store/migrations/000001_init.down.sql`
- Create: `internal/store/migrations.go`
- Create: `internal/store/storetest/db.go`
- Test: `internal/store/migrate_test.go`
- Create: `deploy/docker-compose.dev.yml`
- Modify: `cmd/server/main.go`
- Modify: `Makefile`

**Interfaces:**
- Consumes: `config.Config`
- Produces: `store.Open(ctx, dsn) (*pgxpool.Pool, error)`；`store.Migrate(dsn string) error`；`storetest.NewDB(t) *pgxpool.Pool`

- [ ] **Step 1: 写迁移与 store 的失败测试**

`internal/store/migrate_test.go`：

```go
package store_test

import (
	"context"
	"testing"

	"github.com/decimo/awd-arena/internal/store/storetest"
)

func TestMigrateCreatesCoreTables(t *testing.T) {
	pool := storetest.NewDB(t)
	ctx := context.Background()
	for _, table := range []string{"users", "sessions", "audit_logs", "settings"} {
		var exists bool
		err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema='public' AND table_name=$1)`, table).Scan(&exists)
		if err != nil {
			t.Fatalf("query %s: %v", table, err)
		}
		if !exists {
			t.Fatalf("table %s not created", table)
		}
	}
	var enabled string
	if err := pool.QueryRow(ctx, `SELECT value::text FROM settings WHERE key='allow_public_signup'`).Scan(&enabled); err != nil {
		t.Fatalf("default setting: %v", err)
	}
	if enabled != "true" {
		t.Fatalf("allow_public_signup = %s, want true", enabled)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/store -run TestMigrate -v`
Expected: FAIL，`storetest` / `store` 未定义。

- [ ] **Step 3: 写迁移 SQL**

`internal/store/migrations/000001_init.up.sql`：

```sql
CREATE EXTENSION IF NOT EXISTS citext;

CREATE TABLE users (
    id                 BIGSERIAL PRIMARY KEY,
    username           CITEXT NOT NULL UNIQUE,
    password_hash      TEXT NOT NULL,
    global_role        TEXT NOT NULL DEFAULT 'user' CHECK (global_role IN ('platform_admin', 'user')),
    disabled           BOOLEAN NOT NULL DEFAULT FALSE,
    failed_login_count INTEGER NOT NULL DEFAULT 0,
    locked_until       TIMESTAMPTZ,
    last_login_at      TIMESTAMPTZ,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE sessions (
    id           BYTEA PRIMARY KEY,
    user_id      BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    csrf_token   TEXT NOT NULL,
    ip           TEXT NOT NULL DEFAULT '',
    user_agent   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at   TIMESTAMPTZ NOT NULL
);
CREATE INDEX sessions_user_id_idx ON sessions (user_id);
CREATE INDEX sessions_expires_at_idx ON sessions (expires_at);

CREATE TABLE audit_logs (
    id            BIGSERIAL PRIMARY KEY,
    actor_user_id BIGINT REFERENCES users(id) ON DELETE SET NULL,
    action        TEXT NOT NULL,
    target_type   TEXT,
    target_id     TEXT,
    detail        JSONB NOT NULL DEFAULT '{}'::jsonb,
    ip            TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX audit_logs_created_at_idx ON audit_logs (created_at DESC);
CREATE INDEX audit_logs_actor_idx ON audit_logs (actor_user_id);

CREATE TABLE settings (
    key        TEXT PRIMARY KEY,
    value      JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO settings (key, value) VALUES ('allow_public_signup', 'true'::jsonb);
```

`internal/store/migrations/000001_init.down.sql`：

```sql
DROP TABLE IF EXISTS settings;
DROP TABLE IF EXISTS audit_logs;
DROP TABLE IF EXISTS sessions;
DROP TABLE IF EXISTS users;
DROP EXTENSION IF EXISTS citext;
```

- [ ] **Step 4: 实现连接池与迁移执行器**

`internal/store/store.go`：

```go
package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func Open(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 20
	cfg.MaxConnLifetime = time.Hour
	return pgxpool.NewWithConfig(ctx, cfg)
}
```

`internal/store/migrations.go`：

```go
package store

import (
	"embed"
	"errors"
	"strings"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

func Migrate(databaseURL string) error {
	src, err := iofs.New(migrationsFS, "migrations")
	if err != nil {
		return err
	}
	// pgx/v5 驱动注册的 scheme 是 pgx5。
	url := strings.Replace(databaseURL, "postgres://", "pgx5://", 1)
	m, err := migrate.NewWithSourceInstance("iofs", src, url)
	if err != nil {
		return err
	}
	defer m.Close()
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return err
	}
	return nil
}
```

- [ ] **Step 5: 实现测试数据库助手**

`internal/store/storetest/db.go`：

```go
package storetest

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/awd-arena/internal/store"
)

func NewDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	truncate(t, pool)
	t.Cleanup(func() {
		truncate(t, pool)
		pool.Close()
	})
	return pool
}

func truncate(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`TRUNCATE sessions, audit_logs, users, settings RESTART IDENTITY CASCADE;
		 INSERT INTO settings (key, value) VALUES ('allow_public_signup', 'true'::jsonb);`)
	if err != nil {
		t.Fatalf("truncate: %v", err)
	}
}
```

- [ ] **Step 6: 启动时执行迁移并接上数据库**

修改 `cmd/server/main.go`：在 `cfg` 校验之后加入：

```go
	if err := store.Migrate(cfg.DatabaseURL); err != nil {
		logger.Error("database migration failed", "error", err)
		os.Exit(1)
	}
	pool, err := store.Open(context.Background(), cfg.DatabaseURL)
	if err != nil {
		logger.Error("database connection failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()
```

并把 `httpapi.New` 的依赖扩展为 `httpapi.Deps{Cfg: cfg, Logger: logger, Pool: pool}`；同时在 `internal/httpapi/router.go` 的 `Deps` 中加入 `Pool *pgxpool.Pool`，并增加：

```go
	r.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if err := deps.Pool.Ping(r.Context()); err != nil {
			writeError(w, http.StatusServiceUnavailable, "db_unavailable", "数据库不可用")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
```

- [ ] **Step 7: 写开发用 Compose 并启动 PostgreSQL**

`deploy/docker-compose.dev.yml`：

```yaml
services:
  postgres:
    image: postgres:16-alpine
    environment:
      POSTGRES_USER: arena
      POSTGRES_PASSWORD: arena
      POSTGRES_DB: arena
    ports:
      - "5432:5432"
    volumes:
      - arena-dev-pg:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U arena -d arena"]
      interval: 3s
      timeout: 3s
      retries: 20

volumes:
  arena-dev-pg:
```

Run:

```bash
docker compose -f deploy/docker-compose.dev.yml up -d
```

- [ ] **Step 8: 运行迁移测试**

Run:

```bash
TEST_DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable' \
  go test ./internal/store -run TestMigrate -v
```

Expected: PASS。首次运行会自动建表；重复运行不应报错（`ErrNoChange` 被忽略）。

- [ ] **Step 9: 更新依赖并提交**

Run:

```bash
go get github.com/jackc/pgx/v5@v5.7.1
go get github.com/golang-migrate/migrate/v4@v4.18.1
go mod tidy
git add go.mod go.sum internal/store cmd/server/main.go internal/httpapi/router.go deploy
git commit -m "feat: add postgres migrations, connection pool, and dev compose"
```

---

### Task 3: 密码哈希与用户存储（sqlc）

**Files:**
- Create: `sqlc.yaml`
- Create: `internal/store/schema.sql`
- Create: `internal/store/queries/users.sql`
- Create: `internal/store/db/`（sqlc 生成）
- Create: `internal/auth/password.go`
- Test: `internal/auth/password_test.go`
- Test: `internal/store/users_test.go`
- Modify: `Makefile`

**Interfaces:**
- Consumes: `store.Open`、迁移后的表结构
- Produces: `db.Queries`、`db.New(pgxpool.Pool) *db.Queries`、`db.User`；`auth.HashPassword(string) (string, error)`、`auth.VerifyPassword(string, string) (bool, error)`

- [ ] **Step 1: 写密码哈希的失败测试**

`internal/auth/password_test.go`：

```go
package auth

import "testing"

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
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/auth -run TestHash -v`
Expected: FAIL，`HashPassword` 未定义。

- [ ] **Step 3: 实现 argon2id**

`internal/auth/password.go`：

```go
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	argonTime    = 3
	argonMemory  = 64 * 1024
	argonThreads = 2
	argonKeyLen  = 32
	argonSaltLen = 16
)

func HashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

func VerifyPassword(encoded, password string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, fmt.Errorf("invalid argon2id hash format")
	}
	var memory uint32
	var timeCost uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &timeCost, &threads); err != nil {
		return false, fmt.Errorf("invalid argon2id parameters: %w", err)
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, fmt.Errorf("invalid salt: %w", err)
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false, fmt.Errorf("invalid key: %w", err)
	}
	got := argon2.IDKey([]byte(password), salt, timeCost, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}
```

- [ ] **Step 4: 运行测试确认通过**

Run: `go test ./internal/auth -v`
Expected: PASS。

- [ ] **Step 5: 配置 sqlc 与 schema**

`sqlc.yaml`：

```yaml
version: "2"
sql:
  - engine: "postgresql"
    queries: "internal/store/queries"
    schema: "internal/store/schema.sql"
    gen:
      go:
        package: "db"
        out: "internal/store/db"
        sql_package: "pgx/v5"
        emit_json_tags: true
        overrides:
          - db_type: "citext"
            go_type: "string"
```

`internal/store/schema.sql`：内容与 `000001_init.up.sql` 中的 `CREATE TABLE` 完全一致，但去除 `CREATE EXTENSION`、`INSERT` 和 `CREATE INDEX`（索引不影响 sqlc）。加上注释：

```sql
-- 本文件是 sqlc 的输入，必须与 migrations/000001_init.up.sql 的列定义保持同步。
-- 迁移是运行时权威；修改表结构时同时更新两处，并在 migrate_test 中补充断言。
```

- [ ] **Step 6: 写用户查询**

`internal/store/queries/users.sql`：

```sql
-- name: GetUserByUsername :one
SELECT * FROM users WHERE username = $1;

-- name: GetUserByID :one
SELECT * FROM users WHERE id = $1;

-- name: CreateUser :one
INSERT INTO users (username, password_hash, global_role)
VALUES ($1, $2, $3)
RETURNING *;

-- name: CountPlatformAdmins :one
SELECT count(*) FROM users WHERE global_role = 'platform_admin' AND disabled = false;

-- name: SetUserDisabled :exec
UPDATE users SET disabled = $2, updated_at = now() WHERE id = $1;

-- name: UpdatePassword :exec
UPDATE users SET password_hash = $2, updated_at = now() WHERE id = $1;

-- name: UpdateLoginSuccess :exec
UPDATE users
SET failed_login_count = 0, locked_until = NULL, last_login_at = now(), updated_at = now()
WHERE id = $1;

-- name: UpdateLoginFailure :one
UPDATE users
SET failed_login_count = failed_login_count + 1,
    locked_until = CASE
        WHEN failed_login_count + 1 >= 10 THEN now() + interval '15 minutes'
        ELSE locked_until
    END,
    updated_at = now()
WHERE id = $1
RETURNING failed_login_count, locked_until;
```

Run:

```bash
go install github.com/sqlc-dev/sqlc/cmd/sqlc@v1.27.0
$(go env GOPATH)/bin/sqlc generate
go get github.com/jackc/pgx/v5@v5.7.1
```

Expected: 生成 `internal/store/db/db.go`、`models.go`、`users.sql.go`。

- [ ] **Step 7: 写用户存储的失败测试**

`internal/store/users_test.go`：

```go
package store_test

import (
	"context"
	"testing"

	"github.com/decimo/awd-arena/internal/store/db"
	"github.com/decimo/awd-arena/internal/store/storetest"
)

func TestCreateAndGetUser(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()

	created, err := q.CreateUser(ctx, db.CreateUserParams{
		Username:     "Alice",
		PasswordHash: "hash",
		GlobalRole:   "user",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	got, err := q.GetUserByUsername(ctx, "alice")
	if err != nil {
		t.Fatalf("GetUserByUsername(case-insensitive): %v", err)
	}
	if got.ID != created.ID {
		t.Fatalf("id mismatch: %d != %d", got.ID, created.ID)
	}

	admins, err := q.CountPlatformAdmins(ctx)
	if err != nil || admins != 0 {
		t.Fatalf("CountPlatformAdmins = %d, %v", admins, err)
	}
}
```

- [ ] **Step 8: 运行存储测试**

Run:

```bash
TEST_DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable' \
  go test ./internal/store -run TestCreateAndGetUser -v
```

Expected: PASS。

- [ ] **Step 9: 更新 Makefile 并提交**

在 `Makefile` 增加：

```makefile
.PHONY: generate
generate:
	$(shell go env GOPATH)/bin/sqlc generate
```

Run:

```bash
go mod tidy
git add go.mod go.sum sqlc.yaml internal/store internal/auth Makefile
git commit -m "feat: add argon2id password hashing and sqlc user store"
```

---

### Task 4: 会话令牌与存储

**Files:**
- Create: `internal/auth/session.go`
- Test: `internal/auth/session_test.go`
- Create: `internal/store/queries/sessions.sql`
- Generate: `internal/store/db/sessions.sql.go`
- Test: `internal/store/sessions_test.go`

**Interfaces:**
- Consumes: `db.Queries`
- Produces: `auth.NewSession() (auth.NewSessionData, error)`；`auth.HashToken(string) []byte`；`auth.SessionTTL`；`db.CreateSessionParams` 等

- [ ] **Step 1: 写会话令牌的失败测试**

`internal/auth/session_test.go`：

```go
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
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/auth -run TestNewSession -v`
Expected: FAIL，`NewSession` 未定义。

- [ ] **Step 3: 实现会话令牌**

`internal/auth/session.go`：

```go
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"time"
)

const SessionTTL = 7 * 24 * time.Hour

type NewSessionData struct {
	RawToken  string
	TokenHash []byte
	CSRFToken string
}

func NewSession() (NewSessionData, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return NewSessionData{}, err
	}
	csrf := make([]byte, 32)
	if _, err := rand.Read(csrf); err != nil {
		return NewSessionData{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	return NewSessionData{
		RawToken:  token,
		TokenHash: HashToken(token),
		CSRFToken: hex.EncodeToString(csrf),
	}, nil
}

func HashToken(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}
```

- [ ] **Step 4: 运行测试确认通过**

Run: `go test ./internal/auth -v`
Expected: PASS。

- [ ] **Step 5: 写会话查询**

`internal/store/queries/sessions.sql`：

```sql
-- name: CreateSession :exec
INSERT INTO sessions (id, user_id, csrf_token, ip, user_agent, expires_at)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: GetSession :one
SELECT s.id, s.user_id, s.csrf_token, s.expires_at,
       u.username, u.global_role, u.disabled
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.id = $1 AND s.expires_at > now();

-- name: TouchSession :exec
UPDATE sessions SET last_seen_at = now() WHERE id = $1;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE id = $1;

-- name: DeleteUserSessions :exec
DELETE FROM sessions WHERE user_id = $1;

-- name: DeleteOtherSessions :exec
DELETE FROM sessions WHERE user_id = $1 AND id <> $2;
```

Run: `make generate`
Expected: 生成 `internal/store/db/sessions.sql.go`，包含 `GetSessionRow` 等类型。

- [ ] **Step 6: 写会话存储测试**

`internal/store/sessions_test.go`：

```go
package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/store/db"
	"github.com/decimo/awd-arena/internal/store/storetest"
)

func TestCreateGetDeleteSession(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()

	user, err := q.CreateUser(ctx, db.CreateUserParams{
		Username: "alice", PasswordHash: "hash", GlobalRole: "user",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	s, _ := auth.NewSession()
	expires := time.Now().Add(auth.SessionTTL)
	if err := q.CreateSession(ctx, db.CreateSessionParams{
		ID: s.TokenHash, UserID: user.ID, CsrfToken: s.CSRFToken,
		Ip: "127.0.0.1", UserAgent: "test", ExpiresAt: pgtype.Timestamptz{Time: expires, Valid: true},
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	row, err := q.GetSession(ctx, s.TokenHash)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if row.Username != "alice" || row.CsrfToken != s.CSRFToken {
		t.Fatalf("unexpected session row: %+v", row)
	}

	if err := q.DeleteSession(ctx, s.TokenHash); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, err := q.GetSession(ctx, s.TokenHash); err == nil {
		t.Fatalf("session should be gone")
	}
}
```

- [ ] **Step 7: 运行测试**

Run:

```bash
TEST_DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable' \
  go test ./internal/store -run TestCreateGetDeleteSession -v
```

Expected: PASS。

- [ ] **Step 8: 提交**

Run:

```bash
git add internal/auth internal/store
git commit -m "feat: add session tokens and session store"
```

---

### Task 5: 认证中间件、CSRF/Origin 校验与 `/api/auth/me`

**Files:**
- Create: `internal/httpapi/handlers.go`
- Create: `internal/httpapi/middleware.go`
- Create: `internal/httpapi/auth_me.go`
- Test: `internal/httpapi/middleware_test.go`
- Modify: `internal/httpapi/router.go`
- Modify: `cmd/server/main.go`

**Interfaces:**
- Consumes: `db.Queries`、`auth.HashToken`、`auth.SessionTTL`
- Produces: `Handlers`；`loadSession`、`requireSession`、`requireAdmin`、`csrfProtect`、`checkOrigin`；上下文读取 `sessionFrom(ctx) (SessionUser, bool)`

- [ ] **Step 1: 写中间件的失败测试**

`internal/httpapi/middleware_test.go`（本任务只覆盖会话读取与 CSRF，登录接口在 Task 6）：

```go
package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/config"
	"github.com/decimo/awd-arena/internal/store/db"
	"github.com/decimo/awd-arena/internal/store/storetest"
)

func newTestUserSession(t *testing.T, pool *pgxpool.Pool, q *db.Queries, username, role string) (rawToken, csrf string, userID int64) {
	t.Helper()
	u, err := q.CreateUser(context.Background(), db.CreateUserParams{
		Username: username, PasswordHash: "hash", GlobalRole: role,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	s, _ := auth.NewSession()
	if err := q.CreateSession(context.Background(), db.CreateSessionParams{
		ID: s.TokenHash, UserID: u.ID, CsrfToken: s.CSRFToken,
		Ip: "", UserAgent: "", ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(auth.SessionTTL), Valid: true},
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return s.RawToken, s.CSRFToken, u.ID
}

func TestMeRequiresSession(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestMeReturnsUserAndCSRF(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	token, csrf, _ := newTestUserSession(t, pool, q, "alice", "user")
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		User struct {
			Username string `json:"username"`
			Role     string `json:"role"`
		} `json:"user"`
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.User.Username != "alice" || body.CSRFToken != csrf {
		t.Fatalf("unexpected body: %+v", body)
	}
}

func TestMeRejectsExpiredAndDisabled(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	token, _, userID := newTestUserSession(t, pool, q, "expired", "user")
	// 过期：直接改写 expires_at。
	if _, err := pool.Exec(context.Background(), `UPDATE sessions SET expires_at = now() - interval '1 second' WHERE user_id = $1`, userID); err != nil {
		t.Fatalf("expire: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired status = %d, want 401", rec.Code)
	}

	token2, _, userID2 := newTestUserSession(t, pool, q, "disabled", "user")
	if err := q.SetUserDisabled(context.Background(), db.SetUserDisabledParams{ID: userID2, Disabled: true}); err != nil {
		t.Fatalf("disable: %v", err)
	}
	req2 := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req2.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token2})
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("disabled status = %d, want 403", rec2.Code)
	}
}

func TestCSRFProtect(t *testing.T) {
	h := newHandlers(Deps{Cfg: config.Config{AppEnv: "development"}})
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	protected := h.csrfProtect(inner)

	req := httptest.NewRequest(http.MethodPost, "/anything", nil)
	req = req.WithContext(context.WithValue(req.Context(), sessionKey, SessionUser{CSRFToken: "csrf-abc"}))
	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing csrf status = %d, want 403", rec.Code)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/anything", nil)
	req2 = req2.WithContext(context.WithValue(req2.Context(), sessionKey, SessionUser{CSRFToken: "csrf-abc"}))
	req2.Header.Set("X-CSRF-Token", "csrf-abc")
	rec2 := httptest.NewRecorder()
	protected.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNoContent {
		t.Fatalf("valid csrf status = %d, want 204", rec2.Code)
	}
}
```

> 说明：`newTestUserSession` 显式接收 `*pgxpool.Pool`，便于测试直接构造会话。

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable' \
  go test ./internal/httpapi -run 'TestMe|TestCSRF' -v
```

Expected: FAIL，`Deps.Queries`、`sessionCookieName`、`requireSession` 未定义。

- [ ] **Step 3: 实现 Handlers、会话上下文与中间件**

`internal/httpapi/handlers.go`：

```go
package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/awd-arena/internal/config"
	"github.com/decimo/awd-arena/internal/store/db"
)

const sessionCookieName = "awd_session"

type Handlers struct {
	cfg config.Config
	log *slog.Logger
	pool *pgxpool.Pool
	q    *db.Queries
}

func newHandlers(deps Deps) *Handlers {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Handlers{cfg: deps.Cfg, log: logger, pool: deps.Pool, q: deps.Queries}
}

type SessionUser struct {
	UserID    int64
	Username  string
	Role      string
	Disabled  bool
	SessionID []byte
	CSRFToken string
}

type ctxKey int

const sessionKey ctxKey = iota

func sessionFrom(ctx context.Context) (SessionUser, bool) {
	v, ok := ctx.Value(sessionKey).(SessionUser)
	return v, ok
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (h *Handlers) audit(r *http.Request, actor *int64, action, targetType, targetID string, detail any) {
	raw, _ := json.Marshal(detail)
	var actorID pgtype.Int8
	if actor != nil {
		actorID = pgtype.Int8{Int64: *actor, Valid: true}
	}
	_ = h.q.InsertAuditLog(r.Context(), db.InsertAuditLogParams{
		ActorUserID: actorID,
		Action:      action,
		TargetType:  pgtype.Text{String: targetType, Valid: targetType != ""},
		TargetID:    pgtype.Text{String: targetID, Valid: targetID != ""},
		Detail:      raw,
		Ip:          clientIP(r),
	})
}
```

`internal/httpapi/middleware.go`：

```go
package httpapi

import (
	"context"
	"crypto/subtle"
	"net/http"
	"net/url"
	"strings"

	"github.com/decimo/awd-arena/internal/auth"
)

func (h *Handlers) loadSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookieName)
		if err != nil || cookie.Value == "" {
			next.ServeHTTP(w, r)
			return
		}
		row, err := h.q.GetSession(r.Context(), auth.HashToken(cookie.Value))
		if err != nil {
			next.ServeHTTP(w, r)
			return
		}
		su := SessionUser{
			UserID: row.UserID, Username: row.Username, Role: row.GlobalRole,
			Disabled: row.Disabled, SessionID: row.ID, CSRFToken: row.CsrfToken,
		}
		_ = h.q.TouchSession(r.Context(), row.ID)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey, su)))
	})
}

func (h *Handlers) requireSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		su, ok := sessionFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "请先登录")
			return
		}
		if su.Disabled {
			writeError(w, http.StatusForbidden, "account_disabled", "账号已被禁用")
			return
		}
		next(w, r)
	}
}

func (h *Handlers) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return h.requireSession(func(w http.ResponseWriter, r *http.Request) {
		su, _ := sessionFrom(r.Context())
		if su.Role != "platform_admin" {
			writeError(w, http.StatusForbidden, "forbidden", "需要平台管理员权限")
			return
		}
		next(w, r)
	})
}

func (h *Handlers) csrfProtect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		su, ok := sessionFrom(r.Context())
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		got := r.Header.Get("X-CSRF-Token")
		if subtle.ConstantTimeCompare([]byte(got), []byte(su.CSRFToken)) != 1 {
			writeError(w, http.StatusForbidden, "csrf_failed", "请求校验失败，请刷新页面重试")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handlers) checkOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		origin := r.Header.Get("Origin")
		if origin == "" {
			next.ServeHTTP(w, r)
			return
		}
		u, err := url.Parse(origin)
		allowed := err == nil && (u.Host == r.Host || strings.TrimRight(origin, "/") == h.cfg.PublicBaseURL)
		if !allowed {
			writeError(w, http.StatusForbidden, "bad_origin", "请求来源不被允许")
			return
		}
		next.ServeHTTP(w, r)
	})
}
```

`internal/httpapi/auth_me.go`：

```go
package httpapi

import (
	"net/http"
)

func (h *Handlers) me(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"user": map[string]any{
			"id": su.UserID, "username": su.Username, "role": su.Role,
		},
		"csrf_token": su.CSRFToken,
	})
}
```

- [ ] **Step 4: 扩展路由与依赖**

`internal/httpapi/router.go` 的 `Deps` 增加 `Pool *pgxpool.Pool`、`Queries *db.Queries`；`New` 内构造 `h := newHandlers(deps)`，并在 `/api` 下：

```go
		r.Use(h.loadSession)
		r.Use(h.checkOrigin)
		r.Use(h.csrfProtect)
		r.Get("/auth/me", h.requireSession(h.me))
```

测试辅助函数签名固定为显式传入 `pool`，实现时保持一致：

```go
func newTestUserSession(t *testing.T, pool *pgxpool.Pool, q *db.Queries, username, role string) (string, string, int64)
```

- [ ] **Step 5: 补 `InsertAuditLog` 查询**

`internal/store/queries/audit.sql`：

```sql
-- name: InsertAuditLog :exec
INSERT INTO audit_logs (actor_user_id, action, target_type, target_id, detail, ip)
VALUES ($1, $2, $3, $4, $5, $6);
```

Run: `make generate`

- [ ] **Step 6: 在 main 中装配 Queries**

在 `cmd/server/main.go` 中 `pool` 创建后加入：

```go
	queries := db.New(pool)
```

并在 `httpapi.New` 依赖中加入 `Queries: queries`。

- [ ] **Step 7: 运行测试**

Run:

```bash
TEST_DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable' \
  go test ./internal/httpapi -run 'TestMe|TestCSRF' -v
```

Expected: PASS（过期 401、禁用 403、缺 CSRF 403、正确 CSRF 通过）。

- [ ] **Step 8: 提交**

Run:

```bash
go mod tidy
git add internal/httpapi internal/store cmd/server/main.go
git commit -m "feat: add session middleware, CSRF and origin checks"
```

---

### Task 6: 登录、登出、失败锁定与限流

**Files:**
- Create: `internal/httpapi/auth_login.go`
- Create: `internal/httpapi/ratelimit.go`
- Test: `internal/httpapi/ratelimit_test.go`
- Test: `internal/httpapi/login_test.go`
- Modify: `internal/httpapi/router.go`

**Interfaces:**
- Consumes: Task 5 的 `Handlers`、`requireSession`、`csrfProtect`、`checkOrigin`
- Produces: `login`、`logout` 处理器；`newLoginLimiter()`；Cookie 设置/清除辅助

- [ ] **Step 1: 写限流器的失败测试**

`internal/httpapi/ratelimit_test.go`：

```go
package httpapi

import (
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func TestLimiterAllowsThenBlocks(t *testing.T) {
	l := newKeyedLimiter()
	for i := 0; i < 10; i++ {
		if !l.Allow("k", rate.Limit(10.0/60.0), 10) {
			t.Fatalf("request %d should pass", i+1)
		}
	}
	if l.Allow("k", rate.Limit(10.0/60.0), 10) {
		t.Fatalf("11th request should be blocked")
	}
	if !l.Allow("other", rate.Limit(10.0/60.0), 10) {
		t.Fatalf("different key should pass")
	}
	_ = time.Second
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/httpapi -run TestLimiter -v`
Expected: FAIL，`newKeyedLimiter` 未定义。

- [ ] **Step 3: 实现限流器**

`internal/httpapi/ratelimit.go`：

```go
package httpapi

import (
	"sync"
	"time"

	"golang.org/x/time/rate"
)

type keyedLimiter struct {
	mu      sync.Mutex
	entries map[string]*limiterEntry
}

type limiterEntry struct {
	lim  *rate.Limiter
	seen time.Time
}

func newKeyedLimiter() *keyedLimiter {
	return &keyedLimiter{entries: map[string]*limiterEntry{}}
}

func (l *keyedLimiter) Allow(key string, limit rate.Limit, burst int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	e, ok := l.entries[key]
	if !ok {
		e = &limiterEntry{lim: rate.NewLimiter(limit, burst)}
		l.entries[key] = e
	}
	e.seen = now
	if len(l.entries) > 10000 {
		for k, v := range l.entries {
			if now.Sub(v.seen) > 10*time.Minute {
				delete(l.entries, k)
			}
		}
	}
	return e.lim.Allow()
}
```

- [ ] **Step 4: 运行限流测试**

Run: `go test ./internal/httpapi -run TestLimiter -v`
Expected: PASS。

- [ ] **Step 5: 写登录/登出的失败测试**

`internal/httpapi/login_test.go`：

```go
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/config"
	"github.com/decimo/awd-arena/internal/store/db"
	"github.com/decimo/awd-arena/internal/store/storetest"
)

func newAuthTestServer(t *testing.T) (http.Handler, *pgxpool.Pool, *db.Queries, string, string) {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	hash, err := auth.HashPassword("correct-password")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if _, err := q.CreateUser(context.Background(), db.CreateUserParams{
		Username: "alice", PasswordHash: hash, GlobalRole: "user",
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	h := New(Deps{Cfg: config.Config{AppEnv: "development", PublicBaseURL: "http://localhost:5173"}, Pool: pool, Queries: q})
	return h, pool, q, "alice", "correct-password"
}

func postJSON(t *testing.T, h http.Handler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestLoginSuccessSetsCookie(t *testing.T) {
	h, pool, _, username, password := newAuthTestServer(t)
	rec := postJSON(t, h, "/api/auth/login", map[string]string{"username": username, "password": password})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != sessionCookieName || !cookies[0].HttpOnly {
		t.Fatalf("unexpected cookies: %+v", cookies)
	}
	var count int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE action='auth.login.success'`).Scan(&count); err != nil {
		t.Fatalf("audit query: %v", err)
	}
	if count != 1 {
		t.Fatalf("audit count = %d", count)
	}
}

func TestLogoutInvalidatesSession(t *testing.T) {
	h, _, _, username, password := newAuthTestServer(t)
	loginRec := postJSON(t, h, "/api/auth/login", map[string]string{"username": username, "password": password})
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login status = %d body = %s", loginRec.Code, loginRec.Body.String())
	}
	var body struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(loginRec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	cookie := loginRec.Result().Cookies()[0]

	req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", body.CSRFToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout status = %d body = %s", rec.Code, rec.Body.String())
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req2.AddCookie(cookie)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("me after logout status = %d, want 401", rec2.Code)
	}
}

func TestLoginWrongPasswordAndLockout(t *testing.T) {
	h, _, _, username, _ := newAuthTestServer(t)
	for i := 0; i < 10; i++ {
		rec := postJSON(t, h, "/api/auth/login", map[string]string{"username": username, "password": "wrong"})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, rec.Code)
		}
	}
	rec := postJSON(t, h, "/api/auth/login", map[string]string{"username": username, "password": "correct-password"})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("locked status = %d, want 429", rec.Code)
	}
}

func TestLoginIgnoresSpoofedForwardedForByDefault(t *testing.T) {
	h, _, _, _, _ := newAuthTestServer(t)
	// 使用不存在的用户，避免触发账号锁定，只观察 IP 限流。
	for i := 0; i < 10; i++ {
		raw, _ := json.Marshal(map[string]string{"username": "ghost", "password": "wrong"})
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", "10.0.0."+strconv.Itoa(i+1))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, rec.Code)
		}
	}
	raw, _ := json.Marshal(map[string]string{"username": "ghost", "password": "wrong"})
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", "192.168.1.1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 (spoofed XFF must not reset the limit)", rec.Code)
	}
}
```

- [ ] **Step 6: 运行测试确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable' \
  go test ./internal/httpapi -run 'TestLogin' -v
```

Expected: FAIL，`/api/auth/login` 返回 404 或处理器未定义。

- [ ] **Step 7: 实现登录、登出与 Cookie 辅助**

`internal/httpapi/auth_login.go`：

```go
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/time/rate"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/store/db"
)

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (h *Handlers) setSessionCookie(w http.ResponseWriter, raw string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName, Value: raw, Path: "/",
		HttpOnly: true, Secure: h.cfg.CookieSecure, SameSite: http.SameSiteLaxMode,
		Expires: expires, MaxAge: int(time.Until(expires).Seconds()),
	})
}

func (h *Handlers) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName, Value: "", Path: "/",
		HttpOnly: true, Secure: h.cfg.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
}

func (h *Handlers) login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	key := "login:" + clientIP(r) + ":" + strings.ToLower(req.Username)
	if !h.loginLimiter.Allow(key, rate.Limit(10.0/60.0), 10) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "尝试过于频繁，请稍后再试")
		return
	}

	user, err := h.q.GetUserByUsername(r.Context(), req.Username)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			_, _ = auth.VerifyPassword(h.dummyHash, req.Password)
			h.audit(r, nil, "auth.login.failed", "user", "", map[string]string{"username": req.Username, "reason": "unknown_user"})
			writeError(w, http.StatusUnauthorized, "invalid_credentials", "用户名或密码错误")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if user.Disabled {
		h.audit(r, &user.ID, "auth.login.failed", "user", "", map[string]string{"reason": "disabled"})
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "用户名或密码错误")
		return
	}
	if user.LockedUntil.Valid && user.LockedUntil.Time.After(time.Now()) {
		h.audit(r, &user.ID, "auth.login.failed", "user", "", map[string]string{"reason": "locked"})
		writeError(w, http.StatusTooManyRequests, "locked", "账号暂时锁定，请稍后再试")
		return
	}

	ok, err := auth.VerifyPassword(user.PasswordHash, req.Password)
	if err != nil || !ok {
		_, _ = h.q.UpdateLoginFailure(r.Context(), user.ID)
		h.audit(r, &user.ID, "auth.login.failed", "user", "", map[string]string{"reason": "bad_password"})
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "用户名或密码错误")
		return
	}

	s, err := auth.NewSession()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	expires := time.Now().Add(auth.SessionTTL)
	if err := h.q.CreateSession(r.Context(), db.CreateSessionParams{
		ID: s.TokenHash, UserID: user.ID, CsrfToken: s.CSRFToken,
		Ip: clientIP(r), UserAgent: r.UserAgent(), ExpiresAt: pgtype.Timestamptz{Time: expires, Valid: true},
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := h.q.UpdateLoginSuccess(r.Context(), user.ID); err != nil {
		h.log.Error("update login success", "error", err)
	}
	h.setSessionCookie(w, s.RawToken, expires)
	h.audit(r, &user.ID, "auth.login.success", "user", "", nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"user": map[string]any{"id": user.ID, "username": user.Username, "role": user.GlobalRole},
		"csrf_token": s.CSRFToken,
	})
}

func (h *Handlers) logout(w http.ResponseWriter, r *http.Request) {
	if su, ok := sessionFrom(r.Context()); ok {
		_ = h.q.DeleteSession(context.Background(), su.SessionID)
		h.audit(r, &su.UserID, "auth.logout", "user", "", nil)
	}
	h.clearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
```

在 `Handlers` 增加 `loginLimiter *keyedLimiter`、`dummyHash string`，并在 `newHandlers` 初始化：

```go
	dummy, _ := auth.HashPassword("dummy-password-for-timing-equalization")
	return &Handlers{..., loginLimiter: newKeyedLimiter(), dummyHash: dummy}
```

路由增加：

```go
		r.Post("/auth/login", h.login)
		r.Post("/auth/logout", h.requireSession(h.logout))
```

- [ ] **Step 8: 补依赖并运行测试**

Run:

```bash
go get golang.org/x/time@v0.8.0
go mod tidy
TEST_DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable' \
  go test ./internal/httpapi -run 'TestLogin|TestLimiter' -v
```

Expected: PASS。若锁定测试因第 10 次失败即被锁定而返回 429 而不是 401，将循环改为 9 次并在第 10 次断言 429；行为以“连续 10 次失败后锁定”为准。

- [ ] **Step 9: 提交**

Run:

```bash
git add internal/httpapi go.mod go.sum
git commit -m "feat: add login, logout, lockout, and rate limiting"
```

---

### Task 7: 注册、改密与平台设置

**Files:**
- Create: `internal/httpapi/validate.go`
- Create: `internal/httpapi/auth_register.go`
- Create: `internal/store/queries/settings.sql`
- Test: `internal/httpapi/register_test.go`
- Modify: `internal/httpapi/router.go`

**Interfaces:**
- Consumes: `db.Queries`、`auth.HashPassword`、`auth.VerifyPassword`、`requireSession`
- Produces: `register`、`changePassword` 处理器；`validateUsername(string) string`、`validatePassword(string) string`、`publicSignupAllowed(ctx) bool`

- [ ] **Step 1: 写注册与改密的失败测试**

`internal/httpapi/register_test.go`：

```go
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/config"
	"github.com/decimo/awd-arena/internal/store/db"
	"github.com/decimo/awd-arena/internal/store/storetest"
)

func TestRegisterAndCaseInsensitiveDuplicate(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	rec := postJSON(t, h, "/api/auth/register", map[string]string{
		"username": "Bob", "password": "a-long-password",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("register status = %d body = %s", rec.Code, rec.Body.String())
	}

	rec = postJSON(t, h, "/api/auth/register", map[string]string{
		"username": "bob", "password": "another-long-password",
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate status = %d, want 409", rec.Code)
	}
}

func TestRegisterRespectsSetting(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	if err := q.UpsertSetting(context.Background(), db.UpsertSettingParams{
		Key: "allow_public_signup", Value: []byte("false"),
	}); err != nil {
		t.Fatalf("UpsertSetting: %v", err)
	}
	rec := postJSON(t, h, "/api/auth/register", map[string]string{
		"username": "carol", "password": "a-long-password",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestChangePassword(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	hash, _ := auth.HashPassword("old-password-123")
	user, err := q.CreateUser(context.Background(), db.CreateUserParams{
		Username: "alice", PasswordHash: hash, GlobalRole: "user",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	s, _ := auth.NewSession()
	if err := q.CreateSession(context.Background(), db.CreateSessionParams{
		ID: s.TokenHash, UserID: user.ID, CsrfToken: s.CSRFToken,
		Ip: "", UserAgent: "", ExpiresAt: pgtype.Timestamptz{Time: nowPlusSessionTTL(), Valid: true},
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	raw, _ := json.Marshal(map[string]string{
		"current_password": "old-password-123", "new_password": "new-password-456",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/auth/password", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", s.CSRFToken)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: s.RawToken})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("change password status = %d body = %s", rec.Code, rec.Body.String())
	}

	updated, _ := q.GetUserByID(context.Background(), user.ID)
	ok, err := auth.VerifyPassword(updated.PasswordHash, "new-password-456")
	if err != nil || !ok {
		t.Fatalf("new password not stored: %v", err)
	}
}

func nowPlusSessionTTL() time.Time { return time.Now().Add(auth.SessionTTL) }
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable' \
  go test ./internal/httpapi -run 'TestRegister|TestChangePassword' -v
```

Expected: FAIL，`/api/auth/register` 404、`UpsertSetting` 未定义。

- [ ] **Step 3: 写设置查询与校验辅助**

`internal/store/queries/settings.sql`：

```sql
-- name: GetSetting :one
SELECT value FROM settings WHERE key = $1;

-- name: UpsertSetting :exec
INSERT INTO settings (key, value)
VALUES ($1, $2)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now();
```

Run: `make generate`

`internal/httpapi/validate.go`：

```go
package httpapi

import "regexp"

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,32}$`)

func validateUsername(username string) string {
	if !usernamePattern.MatchString(username) {
		return "用户名需为 3–32 位字母、数字、下划线或短横线"
	}
	return ""
}

func validatePassword(password string) string {
	if len(password) < 10 {
		return "密码至少 10 个字符"
	}
	if len(password) > 128 {
		return "密码不能超过 128 个字符"
	}
	return ""
}
```

- [ ] **Step 4: 实现注册与改密**

`internal/httpapi/auth_register.go`：

```go
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/store/db"
)

type credentialsRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (h *Handlers) publicSignupAllowed(ctx context.Context) bool {
	raw, err := h.q.GetSetting(ctx, "allow_public_signup")
	if err != nil {
		return true
	}
	var enabled bool
	if err := json.Unmarshal(raw, &enabled); err != nil {
		return true
	}
	return enabled
}

func (h *Handlers) register(w http.ResponseWriter, r *http.Request) {
	if !h.publicSignupAllowed(r.Context()) {
		writeError(w, http.StatusForbidden, "registration_closed", "平台已关闭自助注册")
		return
	}
	var req credentialsRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if msg := validateUsername(req.Username); msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_username", msg)
		return
	}
	if msg := validatePassword(req.Password); msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_password", msg)
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	user, err := h.q.CreateUser(r.Context(), db.CreateUserParams{
		Username: req.Username, PasswordHash: hash, GlobalRole: "user",
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeError(w, http.StatusConflict, "username_taken", "用户名已被占用")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	h.audit(r, &user.ID, "auth.register", "user", "", map[string]string{"username": user.Username})
	writeJSON(w, http.StatusCreated, map[string]any{
		"user": map[string]any{"id": user.ID, "username": user.Username, "role": user.GlobalRole},
	})
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (h *Handlers) changePassword(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	var req changePasswordRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	if msg := validatePassword(req.NewPassword); msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_password", msg)
		return
	}
	user, err := h.q.GetUserByID(r.Context(), su.UserID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "账号不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	ok, err := auth.VerifyPassword(user.PasswordHash, req.CurrentPassword)
	if err != nil || !ok {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "当前密码错误")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := h.q.UpdatePassword(r.Context(), db.UpdatePasswordParams{ID: user.ID, PasswordHash: hash}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	_ = h.q.DeleteOtherSessions(r.Context(), db.DeleteOtherSessionsParams{UserID: user.ID, ID: su.SessionID})
	h.audit(r, &user.ID, "auth.password.changed", "user", "", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
```

- [ ] **Step 5: 注册路由并运行测试**

路由增加：

```go
		r.Post("/auth/register", h.register)
		r.Post("/auth/password", h.requireSession(h.changePassword))
```

Run:

```bash
make generate
TEST_DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable' \
  go test ./internal/httpapi -run 'TestRegister|TestChangePassword' -v
```

Expected: PASS。

- [ ] **Step 6: 提交**

Run:

```bash
git add internal/httpapi internal/store queries.sql sqlc.yaml 2>/dev/null || true
git add internal/httpapi internal/store
git commit -m "feat: add registration, password change, and platform settings"
```

---

### Task 8: 首次初始化与并发安全

**Files:**
- Create: `internal/store/setup.go`
- Create: `internal/httpapi/setup.go`
- Test: `internal/httpapi/setup_test.go`
- Modify: `internal/httpapi/router.go`
- Modify: `cmd/server/main.go`

**Interfaces:**
- Consumes: `db.Queries`、`auth.HashPassword`、`store.Open`
- Produces: `store.CreateFirstAdmin(ctx, pool, username, passwordHash) (db.User, error)`；`store.ErrSetupComplete`；`setupStatus`、`setup` 处理器

- [ ] **Step 1: 写并发初始化的失败测试**

`internal/httpapi/setup_test.go`：

```go
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/decimo/awd-arena/internal/config"
	"github.com/decimo/awd-arena/internal/store/db"
	"github.com/decimo/awd-arena/internal/store/storetest"
)

func TestSetupConcurrentOnlyOneAdmin(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{
		AppEnv: "development", AdminBootstrapToken: "setup-token",
	}, Pool: pool, Queries: q})

	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body, _ := json.Marshal(map[string]string{
				"token": "setup-token", "username": "admin", "password": "a-long-password",
			})
			req := httptest.NewRequest(http.MethodPost, "/api/setup", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			codes <- rec.Code
		}()
	}
	wg.Wait()
	close(codes)

	created, conflict := 0, 0
	for code := range codes {
		switch code {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
			conflict++
		default:
			t.Fatalf("unexpected status %d", code)
		}
	}
	if created != 1 || conflict != 1 {
		t.Fatalf("created=%d conflict=%d, want 1/1", created, conflict)
	}
	if n, err := q.CountPlatformAdmins(context.Background()); err != nil || n != 1 {
		t.Fatalf("admin count = %d, %v", n, err)
	}
}

func TestSetupRequiresTokenAndStopsAfterComplete(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{
		AppEnv: "development", AdminBootstrapToken: "setup-token",
	}, Pool: pool, Queries: q})

	rec := postJSON(t, h, "/api/setup", map[string]string{
		"token": "wrong", "username": "admin", "password": "a-long-password",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong token status = %d, want 403", rec.Code)
	}

	rec = postJSON(t, h, "/api/setup", map[string]string{
		"token": "setup-token", "username": "admin", "password": "a-long-password",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup status = %d body = %s", rec.Code, rec.Body.String())
	}

	rec = postJSON(t, h, "/api/setup", map[string]string{
		"token": "setup-token", "username": "admin2", "password": "a-long-password",
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("second setup status = %d, want 409", rec.Code)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable' \
  go test ./internal/httpapi -run TestSetup -v
```

Expected: FAIL，`/api/setup` 404 或 `CreateFirstAdmin` 未定义。

- [ ] **Step 3: 实现事务内的首个管理员创建**

`internal/store/setup.go`：

```go
package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/awd-arena/internal/store/db"
)

var ErrSetupComplete = errors.New("setup already complete")

func CreateFirstAdmin(ctx context.Context, pool *pgxpool.Pool, username, passwordHash string) (db.User, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return db.User{}, err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(20261128)); err != nil {
		return db.User{}, err
	}
	q := db.New(tx)
	n, err := q.CountPlatformAdmins(ctx)
	if err != nil {
		return db.User{}, err
	}
	if n > 0 {
		return db.User{}, ErrSetupComplete
	}
	user, err := q.CreateUser(ctx, db.CreateUserParams{
		Username: username, PasswordHash: passwordHash, GlobalRole: "platform_admin",
	})
	if err != nil {
		return db.User{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return db.User{}, err
	}
	return user, nil
}
```

- [ ] **Step 4: 实现初始化接口**

`internal/httpapi/setup.go`：

```go
package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/store"
)

func (h *Handlers) setupStatus(w http.ResponseWriter, r *http.Request) {
	n, err := h.q.CountPlatformAdmins(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"needs_setup": n == 0})
}

type setupRequest struct {
	Token    string `json:"token"`
	Username string `json:"username"`
	Password string `json:"password"`
}

func (h *Handlers) setup(w http.ResponseWriter, r *http.Request) {
	var req setupRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	n, err := h.q.CountPlatformAdmins(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if n > 0 {
		writeError(w, http.StatusConflict, "setup_complete", "平台已完成初始化")
		return
	}
	if subtle.ConstantTimeCompare([]byte(req.Token), []byte(h.cfg.AdminBootstrapToken)) != 1 {
		writeError(w, http.StatusForbidden, "invalid_token", "初始化令牌错误")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if msg := validateUsername(req.Username); msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_username", msg)
		return
	}
	if msg := validatePassword(req.Password); msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_password", msg)
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	user, err := store.CreateFirstAdmin(r.Context(), h.pool, req.Username, hash)
	if err != nil {
		if errors.Is(err, store.ErrSetupComplete) {
			writeError(w, http.StatusConflict, "setup_complete", "平台已完成初始化")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	h.audit(r, &user.ID, "platform.setup", "user", "", map[string]string{"username": user.Username})
	writeJSON(w, http.StatusCreated, map[string]any{
		"user": map[string]any{"id": user.ID, "username": user.Username, "role": user.GlobalRole},
	})
}
```

路由增加（无需登录）：

```go
		r.Get("/setup/status", h.setupStatus)
		r.Post("/setup", h.setup)
```

- [ ] **Step 5: 启动时校验初始化令牌**

`cmd/server/main.go` 在 `queries := db.New(pool)` 之后加入：

```go
	adminCount, err := queries.CountPlatformAdmins(context.Background())
	if err != nil {
		logger.Error("count platform admins failed", "error", err)
		os.Exit(1)
	}
	if adminCount == 0 && cfg.AdminBootstrapToken == "" {
		logger.Error("platform has no admin; set ADMIN_BOOTSTRAP_TOKEN to complete setup")
		os.Exit(1)
	}
```

- [ ] **Step 6: 运行测试**

Run:

```bash
TEST_DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable' \
  go test ./internal/httpapi -run TestSetup -race -v
```

Expected: PASS；并发测试只产生一个 201。

- [ ] **Step 7: 提交**

Run:

```bash
git add internal/store/setup.go internal/httpapi cmd/server/main.go
git commit -m "feat: add first-run setup with concurrent-safe admin creation"
```

---

### Task 9: 管理端用户接口与 RBAC

**Files:**
- Create: `internal/store/admin_users.go`
- Create: `internal/httpapi/admin_users.go`
- Test: `internal/httpapi/admin_users_test.go`
- Test: `internal/store/admin_users_test.go`
- Modify: `internal/httpapi/router.go`

**Interfaces:**
- Consumes: `requireAdmin`、`db.Queries`、`auth.HashPassword`
- Produces: `store.SetUserDisabledSafe(ctx, pool, id, disabled) (db.User, error)`；`store.ErrLastAdmin`；管理接口 `/api/admin/users*`

- [ ] **Step 1: 写“不能禁用最后一个管理员”的失败测试**

`internal/store/admin_users_test.go`：

```go
package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/decimo/awd-arena/internal/store"
	"github.com/decimo/awd-arena/internal/store/db"
	"github.com/decimo/awd-arena/internal/store/storetest"
)

func TestCannotDisableLastAdmin(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()

	admin, err := q.CreateUser(ctx, db.CreateUserParams{
		Username: "root", PasswordHash: "hash", GlobalRole: "platform_admin",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	if _, err := store.SetUserDisabledSafe(ctx, pool, admin.ID, true); !errors.Is(err, store.ErrLastAdmin) {
		t.Fatalf("err = %v, want ErrLastAdmin", err)
	}

	_, err = q.CreateUser(ctx, db.CreateUserParams{
		Username: "root2", PasswordHash: "hash", GlobalRole: "platform_admin",
	})
	if err != nil {
		t.Fatalf("CreateUser second admin: %v", err)
	}
	if _, err := store.SetUserDisabledSafe(ctx, pool, admin.ID, true); err != nil {
		t.Fatalf("disable with two admins: %v", err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable' \
  go test ./internal/store -run TestCannotDisableLastAdmin -v
```

Expected: FAIL，`SetUserDisabledSafe` 未定义。

- [ ] **Step 3: 实现受保护的用户禁用**

`internal/store/admin_users.go`：

```go
package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/awd-arena/internal/store/db"
)

var ErrLastAdmin = errors.New("cannot disable the last active platform admin")

func SetUserDisabledSafe(ctx context.Context, pool *pgxpool.Pool, id int64, disabled bool) (db.User, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return db.User{}, err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(20261128)); err != nil {
		return db.User{}, err
	}
	q := db.New(tx)
	target, err := q.GetUserByID(ctx, id)
	if err != nil {
		return db.User{}, err
	}
	if disabled && target.GlobalRole == "platform_admin" {
		n, err := q.CountPlatformAdmins(ctx)
		if err != nil {
			return db.User{}, err
		}
		if n <= 1 {
			return db.User{}, ErrLastAdmin
		}
	}
	if err := q.SetUserDisabled(ctx, db.SetUserDisabledParams{ID: id, Disabled: disabled}); err != nil {
		return db.User{}, err
	}
	target.Disabled = disabled
	if err := tx.Commit(ctx); err != nil {
		return db.User{}, err
	}
	return target, nil
}
```

- [ ] **Step 4: 写管理接口的失败测试**

`internal/httpapi/admin_users_test.go`：

```go
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/config"
	"github.com/decimo/awd-arena/internal/store/db"
	"github.com/decimo/awd-arena/internal/store/storetest"
)

func TestAdminUsersRequireRole(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	token, csrf, _ := newTestUserSession(t, pool, q, "member", "user")
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	raw, _ := json.Marshal(map[string]string{"username": "newuser", "password": "a-long-password", "role": "user"})
	req := httptest.NewRequest(http.MethodPost, "/api/admin/users", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestAdminCreatesUserAndResetsPassword(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	token, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	createBody, _ := json.Marshal(map[string]string{
		"username": "alice", "password": "alice-password-123", "role": "user",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/admin/users", bytes.NewReader(createBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d body = %s", rec.Code, rec.Body.String())
	}

	resetBody, _ := json.Marshal(map[string]string{"new_password": "reset-password-456"})
	req = httptest.NewRequest(http.MethodPost, "/api/admin/users/2/reset-password", bytes.NewReader(resetBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("reset status = %d body = %s", rec.Code, rec.Body.String())
	}

	alice, err := q.GetUserByID(context.Background(), 2)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	ok, _ := auth.VerifyPassword(alice.PasswordHash, "reset-password-456")
	if !ok {
		t.Fatalf("password not reset")
	}
}
```

- [ ] **Step 5: 运行测试确认失败**

Run:

```bash
TEST_DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable' \
  go test ./internal/httpapi -run TestAdmin -v
```

Expected: FAIL，管理路由未注册。

- [ ] **Step 6: 实现管理接口**

`internal/httpapi/admin_users.go`：

```go
package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/decimo/awd-arena/internal/auth"
	"github.com/decimo/awd-arena/internal/store"
	"github.com/decimo/awd-arena/internal/store/db"
)

type adminCreateUserRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

func (h *Handlers) adminCreateUser(w http.ResponseWriter, r *http.Request) {
	var req adminCreateUserRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	if req.Role != "user" && req.Role != "platform_admin" {
		writeError(w, http.StatusBadRequest, "invalid_role", "角色不合法")
		return
	}
	if msg := validateUsername(req.Username); msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_username", msg)
		return
	}
	if msg := validatePassword(req.Password); msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_password", msg)
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	user, err := h.q.CreateUser(r.Context(), db.CreateUserParams{
		Username: req.Username, PasswordHash: hash, GlobalRole: req.Role,
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeError(w, http.StatusConflict, "username_taken", "用户名已被占用")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.audit(r, &su.UserID, "admin.user.created", "user", strconv.FormatInt(user.ID, 10), map[string]string{"username": user.Username, "role": user.GlobalRole})
	writeJSON(w, http.StatusCreated, map[string]any{
		"user": map[string]any{"id": user.ID, "username": user.Username, "role": user.GlobalRole},
	})
}

func (h *Handlers) adminUpdateUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_id", "用户 ID 不合法")
		return
	}
	var req struct {
		Disabled *bool `json:"disabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil || req.Disabled == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	user, err := store.SetUserDisabledSafe(r.Context(), h.pool, id, *req.Disabled)
	if err != nil {
		if errors.Is(err, store.ErrLastAdmin) {
			writeError(w, http.StatusConflict, "last_admin", "不能禁用最后一个平台管理员")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.audit(r, &su.UserID, "admin.user.disabled_changed", "user", strconv.FormatInt(id, 10), map[string]any{"disabled": user.Disabled})
	writeJSON(w, http.StatusOK, map[string]any{"user": map[string]any{"id": user.ID, "disabled": user.Disabled}})
}

func (h *Handlers) adminResetPassword(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_id", "用户 ID 不合法")
		return
	}
	var req struct {
		NewPassword string `json:"new_password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return
	}
	if msg := validatePassword(req.NewPassword); msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_password", msg)
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := h.q.UpdatePassword(r.Context(), db.UpdatePasswordParams{ID: id, PasswordHash: hash}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	_ = h.q.DeleteUserSessions(r.Context(), id)
	su, _ := sessionFrom(r.Context())
	h.audit(r, &su.UserID, "admin.user.password_reset", "user", strconv.FormatInt(id, 10), nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
```

路由增加：

```go
		r.Route("/admin", func(r chi.Router) {
			r.Post("/users", h.requireAdmin(h.adminCreateUser))
			r.Patch("/users/{id}", h.requireAdmin(h.adminUpdateUser))
			r.Post("/users/{id}/reset-password", h.requireAdmin(h.adminResetPassword))
		})
```

- [ ] **Step 7: 运行测试**

Run:

```bash
TEST_DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable' \
  go test ./internal/store ./internal/httpapi -run 'TestCannot|TestAdmin' -v
```

Expected: PASS。

- [ ] **Step 8: 提交**

Run:

```bash
git add internal/store internal/httpapi
git commit -m "feat: add admin user management with last-admin protection"
```

---

### Task 10: 前端骨架、登录与初始化页面

**Files:**
- Create: `web/`（Vite 脚手架）
- Create: `web/vite.config.ts`
- Create: `web/vitest.config.ts`
- Create: `web/src/lib/api.ts`
- Test: `web/src/lib/api.test.ts`
- Create: `web/src/lib/auth.tsx`
- Create: `web/src/router.tsx`
- Create: `web/src/pages/LoginPage.tsx`
- Create: `web/src/pages/SetupPage.tsx`
- Create: `web/src/pages/AdminPage.tsx`
- Create: `web/src/components/AppShell.tsx`
- Create: `web/src/main.tsx`
- Create: `web/src/test/setup.ts`
- Modify: `web/src/index.css`
- Modify: `web/package.json`

**Interfaces:**
- Consumes: 后端 `/api/auth/*`、`/api/setup*`
- Produces: 可登录的管理端壳；`api<T>(path, init)`、`setCSRFToken`、`useMe()`

- [ ] **Step 1: 创建 Vite 应用并安装依赖**

```bash
cd /home/decimo/awd_platform/arena
pnpm create vite web --template react-ts
cd web
pnpm add @tanstack/react-router @tanstack/react-query react-hook-form @hookform/resolvers zod clsx tailwind-merge class-variance-authority lucide-react sonner
pnpm add -D tailwindcss @tailwindcss/vite vitest jsdom @testing-library/react @testing-library/jest-dom @types/node
```

Expected: 生成 `web/` 项目骨架。

- [ ] **Step 2: 配置 Vite、Vitest 与路径别名**

`web/vite.config.ts`：

```ts
import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  server: { proxy: { '/api': 'http://localhost:8080' } },
  build: { outDir: '../internal/webui/dist', emptyOutDir: false },
})
```

`web/vitest.config.ts`：

```ts
import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vitest/config'
import react from '@vitejs/plugin-react'

export default defineConfig({
  plugins: [react()],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  test: { environment: 'jsdom', setupFiles: './src/test/setup.ts' },
})
```

`web/tsconfig.app.json` 的 `compilerOptions` 增加：

```json
"baseUrl": ".",
"paths": { "@/*": ["./src/*"] }
```

`web/package.json` 的 `scripts` 增加：

```json
"test": "vitest run"
```

完成别名配置后，把 `web/src/index.css` 的现有内容替换为第一行 `@import "tailwindcss";`，再初始化 shadcn：

```bash
cd web
pnpm dlx shadcn@latest init -d
pnpm dlx shadcn@latest add button input card label sonner
```

Expected: 生成 `web/src/components/ui/*` 与 `components.json`。

- [ ] **Step 3: 写 API 客户端的失败测试**

`web/src/test/setup.ts`：

```ts
import '@testing-library/jest-dom/vitest'
```

`web/src/lib/api.test.ts`：

```ts
import { afterEach, describe, expect, it, vi } from 'vitest'
import { api, setCSRFToken } from './api'

describe('api client', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    setCSRFToken('')
  })

  it('adds the CSRF header on unsafe methods', async () => {
    setCSRFToken('csrf-123')
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    )
    vi.stubGlobal('fetch', fetchMock)

    await api('/submissions', { method: 'POST', body: JSON.stringify({ flag: 'x' }) })

    const init = fetchMock.mock.calls[0][1] as RequestInit
    expect(new Headers(init.headers).get('X-CSRF-Token')).toBe('csrf-123')
    expect(init.credentials).toBe('include')
  })

  it('does not add the CSRF header on GET', async () => {
    setCSRFToken('csrf-123')
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    )
    vi.stubGlobal('fetch', fetchMock)

    await api('/auth/me')
    const init = fetchMock.mock.calls[0][1] as RequestInit
    expect(new Headers(init.headers).get('X-CSRF-Token')).toBeNull()
  })
})
```

- [ ] **Step 4: 运行测试确认失败**

Run: `pnpm -C web test`
Expected: FAIL，`./api` 不存在。

- [ ] **Step 5: 实现 API 客户端与认证 Hook**

`web/src/lib/api.ts`：

```ts
let csrfToken = ''

export function setCSRFToken(token: string) {
  csrfToken = token
}

export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
    message: string,
  ) {
    super(message)
  }
}

export async function api<T>(path: string, init: RequestInit = {}): Promise<T> {
  const method = (init.method ?? 'GET').toUpperCase()
  const headers = new Headers(init.headers)
  if (init.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json')
  }
  if (!['GET', 'HEAD', 'OPTIONS'].includes(method) && csrfToken) {
    headers.set('X-CSRF-Token', csrfToken)
  }
  const res = await fetch(`/api${path}`, { ...init, headers, credentials: 'include' })
  if (!res.ok) {
    let code = 'http_error'
    let message = res.statusText || '请求失败'
    try {
      const body = await res.json()
      code = body?.error?.code ?? code
      message = body?.error?.message ?? message
    } catch {
      // 非 JSON 错误响应，保留状态文本。
    }
    throw new ApiError(res.status, code, message)
  }
  if (res.status === 204) {
    return undefined as T
  }
  return (await res.json()) as T
}
```

`web/src/lib/auth.tsx`：

```tsx
import { useQuery } from '@tanstack/react-query'
import { ApiError, api, setCSRFToken } from './api'

export type Me = {
  user: { id: number; username: string; role: string }
  csrf_token: string
}

export function useMe() {
  return useQuery({
    queryKey: ['me'],
    queryFn: async (): Promise<Me | null> => {
      try {
        const me = await api<Me>('/auth/me')
        setCSRFToken(me.csrf_token)
        return me
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          return null
        }
        throw err
      }
    },
    retry: false,
    staleTime: 30_000,
  })
}
```

- [ ] **Step 6: 运行 API 测试**

Run: `pnpm -C web test`
Expected: PASS。

- [ ] **Step 7: 实现页面与路由**

`web/src/router.tsx`：

```tsx
import { createRootRoute, createRoute, createRouter, Navigate } from '@tanstack/react-router'
import { AdminPage } from './pages/AdminPage'
import { LoginPage } from './pages/LoginPage'
import { SetupPage } from './pages/SetupPage'
import { Root } from './components/AppShell'
import { useMe } from './lib/auth'

const rootRoute = createRootRoute({ component: Root })

function HomeRedirect() {
  const me = useMe()
  if (me.isLoading) {
    return <p className="p-8">正在进入控制台…</p>
  }
  return <Navigate to={me.data ? '/admin' : '/login'} />
}

const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  component: HomeRedirect,
})

const loginRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/login',
  component: LoginPage,
})

const setupRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/setup',
  component: SetupPage,
})

const adminRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/admin',
  component: AdminPage,
})

export const router = createRouter({
  routeTree: rootRoute.addChildren([indexRoute, loginRoute, setupRoute, adminRoute]),
})

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}
```

`web/src/components/AppShell.tsx`：

```tsx
import { Link, Outlet } from '@tanstack/react-router'
import { Toaster } from '@/components/ui/sonner'

export function Root() {
  return (
    <div className="min-h-full">
      <header className="border-b border-white/10 px-6 py-4">
        <Link to="/admin" className="text-lg font-semibold tracking-wide text-cyan-300">
          AWD Arena
        </Link>
      </header>
      <main className="mx-auto w-full max-w-6xl p-6">
        <Outlet />
      </main>
      <Toaster theme="dark" />
    </div>
  )
}
```

`web/src/pages/LoginPage.tsx`：

```tsx
import { useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { useState, type FormEvent } from 'react'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { api, ApiError } from '@/lib/api'

export function LoginPage() {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const navigate = useNavigate()
  const queryClient = useQueryClient()

  async function onSubmit(event: FormEvent) {
    event.preventDefault()
    setError('')
    try {
      await api('/auth/login', {
        method: 'POST',
        body: JSON.stringify({ username, password }),
      })
      await queryClient.invalidateQueries({ queryKey: ['me'] })
      await navigate({ to: '/admin' })
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '登录失败')
    }
  }

  return (
    <div className="flex min-h-[70vh] items-center justify-center">
      <Card className="w-full max-w-sm">
        <CardHeader>
          <CardTitle>登录</CardTitle>
        </CardHeader>
        <CardContent>
          <form className="space-y-4" onSubmit={onSubmit}>
            <div className="space-y-2">
              <Label htmlFor="username">用户名</Label>
              <Input id="username" value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" />
            </div>
            <div className="space-y-2">
              <Label htmlFor="password">密码</Label>
              <Input id="password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" />
            </div>
            {error && <p className="text-sm text-red-400">{error}</p>}
            <Button type="submit" className="w-full">登录</Button>
          </form>
        </CardContent>
      </Card>
    </div>
  )
}
```

`web/src/pages/SetupPage.tsx`：

```tsx
import { useQuery } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { useEffect, useState, type FormEvent } from 'react'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { api, ApiError } from '@/lib/api'

type SetupStatus = { needs_setup: boolean }

export function SetupPage() {
  const [token, setToken] = useState('')
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const navigate = useNavigate()
  const status = useQuery({
    queryKey: ['setup-status'],
    queryFn: () => api<SetupStatus>('/setup/status'),
  })

  useEffect(() => {
    if (status.data && !status.data.needs_setup) {
      void navigate({ to: '/login' })
    }
  }, [status.data, navigate])

  if (status.data && !status.data.needs_setup) {
    return null
  }

  async function onSubmit(event: FormEvent) {
    event.preventDefault()
    setError('')
    try {
      await api('/setup', {
        method: 'POST',
        body: JSON.stringify({ token, username, password }),
      })
      await navigate({ to: '/login' })
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '初始化失败')
    }
  }

  return (
    <div className="flex min-h-[70vh] items-center justify-center">
      <Card className="w-full max-w-md">
        <CardHeader>
          <CardTitle>初始化平台</CardTitle>
        </CardHeader>
        <CardContent>
          <form className="space-y-4" onSubmit={onSubmit}>
            <div className="space-y-2">
              <Label htmlFor="token">初始化令牌</Label>
              <Input id="token" value={token} onChange={(e) => setToken(e.target.value)} />
            </div>
            <div className="space-y-2">
              <Label htmlFor="username">管理员用户名</Label>
              <Input id="username" value={username} onChange={(e) => setUsername(e.target.value)} />
            </div>
            <div className="space-y-2">
              <Label htmlFor="password">管理员密码</Label>
              <Input id="password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} />
            </div>
            {error && <p className="text-sm text-red-400">{error}</p>}
            <Button type="submit" className="w-full">创建管理员</Button>
          </form>
        </CardContent>
      </Card>
    </div>
  )
}
```

`web/src/pages/AdminPage.tsx`：

```tsx
import { useNavigate } from '@tanstack/react-router'
import { useEffect } from 'react'
import { useMe } from '@/lib/auth'

export function AdminPage() {
  const me = useMe()
  const navigate = useNavigate()

  useEffect(() => {
    if (me.isSuccess && !me.data) {
      void navigate({ to: '/login' })
    }
  }, [me.isSuccess, me.data, navigate])

  if (me.isLoading) {
    return <p className="text-slate-400">加载中…</p>
  }
  if (!me.data) {
    return null
  }

  return (
    <section className="space-y-6">
      <div>
        <h1 className="text-2xl font-semibold">控制台</h1>
        <p className="mt-1 text-sm text-slate-400">
          已登录为 {me.data.user.username}（{me.data.user.role}）。赛事与靶机功能将在下一阶段接入。
        </p>
      </div>
      <div className="rounded-xl border border-white/10 bg-white/5 p-6">
        <p className="text-slate-300">平台基础服务运行正常。</p>
      </div>
    </section>
  )
}
```

`web/src/main.tsx`：

```tsx
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider } from '@tanstack/react-router'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { router } from './router'
import './index.css'

const queryClient = new QueryClient()

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  </StrictMode>,
)
```

`web/src/index.css`：在 shadcn 生成的样式末尾追加：

```css
html,
body,
#root {
  min-height: 100%;
}

body {
  background:
    radial-gradient(1200px 600px at 15% -10%, rgba(34, 211, 238, 0.12), transparent 60%),
    radial-gradient(900px 500px at 100% 0%, rgba(167, 139, 250, 0.12), transparent 55%),
    #0b1020;
  color: #e2e8f0;
}
```

- [ ] **Step 8: 启动前后端做人工验证**

Terminal A：

```bash
docker compose -f deploy/docker-compose.dev.yml up -d
cp .env.example .env
# 编辑 .env，把 SECRET_KEY 换成 32+ 字节随机值；ADMIN_BOOTSTRAP_TOKEN 保留示例值
set -a && . ./.env && set +a
go run ./cmd/server
```

Terminal B：

```bash
pnpm -C web dev
```

浏览 `http://localhost:5173/setup`：用 `.env` 中的令牌创建管理员；随后 `/login` 登录，进入 `/admin`。

- [ ] **Step 9: 运行前端测试与构建并提交**

Run:

```bash
pnpm -C web test
pnpm -C web build
git add web
git commit -m "feat: add React admin shell with login and setup flows"
```

---

### Task 11: 前端内嵌、生产镜像与 SPA 回退

**Files:**
- Create: `internal/webui/webui.go`
- Test: `internal/webui/webui_test.go`
- Create: `internal/webui/dist/.gitkeep`
- Modify: `internal/httpapi/router.go`
- Test: `internal/httpapi/spa_test.go`
- Create: `Dockerfile`
- Create: `.dockerignore`
- Create: `deploy/docker-compose.yml`
- Create: `deploy/.env.example`
- Create: `deploy/Caddyfile`

**Interfaces:**
- Consumes: `web` 构建产物（`internal/webui/dist`）
- Produces: `webui.Handler() http.Handler`、`webui.New(fs.FS) http.Handler`；`httpapi.Deps.WebFS fs.FS`

- [ ] **Step 1: 写 SPA 回退的失败测试**

`internal/webui/webui_test.go`：

```go
package webui

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestServeIndexAndAssets(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":    &fstest.MapFile{Data: []byte("<html>app</html>")},
		"assets/app.js": &fstest.MapFile{Data: []byte("console.log(1)")},
	}
	h := New(fsys)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "<html>app</html>" {
		t.Fatalf("index fallback: %d %q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "console.log(1)" {
		t.Fatalf("asset: %d %q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/missing.js", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing asset status = %d, want 404", rec.Code)
	}
}

func TestMissingIndex(t *testing.T) {
	h := New(fstest.MapFS{})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/webui -v`
Expected: FAIL，`New` 未定义。

- [ ] **Step 3: 实现内嵌静态服务**

`internal/webui/dist/.gitkeep`（空文件）。

`internal/webui/webui.go`：

```go
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var embedded embed.FS

func Handler() http.Handler {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		return unavailable()
	}
	return New(sub)
}

func New(fsys fs.FS) http.Handler {
	files := http.FileServerFS(fsys)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" || p == "." {
			serveIndex(fsys, w, r)
			return
		}
		if info, err := fs.Stat(fsys, p); err == nil && !info.IsDir() {
			files.ServeHTTP(w, r)
			return
		}
		if strings.Contains(path.Base(p), ".") {
			http.NotFound(w, r)
			return
		}
		serveIndex(fsys, w, r)
	})
}

func serveIndex(fsys fs.FS, w http.ResponseWriter, _ *http.Request) {
	body, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		http.Error(w, "前端尚未构建，请运行 pnpm -C web build", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(body)
}

func unavailable() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "前端尚未构建，请运行 pnpm -C web build", http.StatusServiceUnavailable)
	})
}
```

- [ ] **Step 4: 运行 webui 测试**

Run: `go test ./internal/webui -v`
Expected: PASS。

- [ ] **Step 5: 写路由级 SPA/API 边界测试**

`internal/httpapi/spa_test.go`：

```go
package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/decimo/awd-arena/internal/config"
)

func TestSPAFallbackAndAPI404(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":    &fstest.MapFile{Data: []byte("<html>app</html>")},
		"assets/app.js": &fstest.MapFile{Data: []byte("console.log(1)")},
	}
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, WebFS: fsys})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "app") {
		t.Fatalf("SPA route: %d %q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/does-not-exist", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("api 404 status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("api 404 content-type = %q", ct)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("api 404 is not JSON: %v", err)
	}
}
```

- [ ] **Step 6: 运行测试确认失败，然后接通路由**

Run: `go test ./internal/httpapi -run TestSPA -v`
Expected: FAIL，`Deps.WebFS` 未定义或 SPA 未接入。

修改 `internal/httpapi/router.go`：`Deps` 增加 `WebFS fs.FS`；`New` 末尾：

```go
	webHandler := webui.Handler()
	if deps.WebFS != nil {
		webHandler = webui.New(deps.WebFS)
	}
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusNotFound, "not_found", "接口不存在")
			return
		}
		webHandler.ServeHTTP(w, r)
	})
```

Run: `go test ./internal/httpapi -run TestSPA -v`
Expected: PASS。

- [ ] **Step 7: 写 Dockerfile 与生产 Compose**

`Dockerfile`：

```dockerfile
FROM node:22-alpine AS web
WORKDIR /app/web
RUN corepack enable
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /app/internal/webui/dist ./internal/webui/dist
RUN CGO_ENABLED=0 go build -trimpath -o /out/platform ./cmd/server

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/platform /platform
EXPOSE 8080
ENTRYPOINT ["/platform"]
```

`.dockerignore`：

```gitignore
.git
bin
data
web/node_modules
web/dist
checkers
.env
```

`deploy/docker-compose.yml`：

```yaml
services:
  platform:
    build: ..
    environment:
      APP_ENV: production
      HTTP_ADDR: :8080
      PUBLIC_BASE_URL: ${PUBLIC_BASE_URL}
      DATABASE_URL: postgres://arena:${POSTGRES_PASSWORD}@postgres:5432/arena?sslmode=disable
      SECRET_KEY: ${SECRET_KEY}
      ADMIN_BOOTSTRAP_TOKEN: ${ADMIN_BOOTSTRAP_TOKEN}
      CHECKER_DIR: /checkers
      UPLOAD_DIR: /data/uploads
      PORT_RANGE_START: ${PORT_RANGE_START:-20000}
      PORT_RANGE_END: ${PORT_RANGE_END:-30000}
      TRUST_PROXY: "true"
      TZ: ${TZ:-Asia/Shanghai}
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - ../checkers:/checkers:ro
      - arena-uploads:/data/uploads
    depends_on:
      postgres:
        condition: service_healthy

  postgres:
    image: postgres:16-alpine
    environment:
      POSTGRES_USER: arena
      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD}
      POSTGRES_DB: arena
    volumes:
      - arena-pg:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U arena -d arena"]
      interval: 5s
      timeout: 3s
      retries: 20

  caddy:
    image: caddy:2-alpine
    environment:
      PUBLIC_DOMAIN: ${PUBLIC_DOMAIN:-localhost}
    ports:
      - "80:80"
      - "443:443"
    volumes:
      - ./Caddyfile:/etc/caddy/Caddyfile:ro
      - caddy-data:/data
      - caddy-config:/config
    depends_on:
      - platform

volumes:
  arena-pg:
  arena-uploads:
  caddy-data:
  caddy-config:
```

`deploy/Caddyfile`：

```caddyfile
{$PUBLIC_DOMAIN:localhost} {
	encode gzip
	reverse_proxy platform:8080
}
```

`deploy/.env.example`：

```bash
POSTGRES_PASSWORD=replace-with-strong-password
SECRET_KEY=replace-with-at-least-32-random-bytes
ADMIN_BOOTSTRAP_TOKEN=replace-with-one-time-token
PUBLIC_BASE_URL=https://ctf.example.com
PUBLIC_DOMAIN=ctf.example.com
PORT_RANGE_START=20000
PORT_RANGE_END=30000
TZ=Asia/Shanghai
```

- [ ] **Step 8: 构建镜像并验证**

Run:

```bash
pnpm -C web build
go build ./...
docker build -t awd-arena:dev .
```

Expected: 镜像构建成功；`internal/webui/dist/index.html` 存在。

- [ ] **Step 9: 提交**

Run:

```bash
git add internal/webui internal/httpapi/router.go internal/httpapi/spa_test.go Dockerfile .dockerignore deploy
git commit -m "feat: embed SPA asset serving and add production compose"
```

---

### Task 12: `platform doctor` 自检

**Files:**
- Create: `internal/doctor/doctor.go`
- Test: `internal/doctor/doctor_test.go`
- Modify: `cmd/server/main.go`
- Modify: `Makefile`

**Interfaces:**
- Consumes: `config.Config`、`store.Open`
- Produces: `doctor.Run(ctx, cfg, io.Writer) int`；`doctor.Checks(ctx, cfg) []doctor.Check`

- [ ] **Step 1: 写自检的失败测试**

`internal/doctor/doctor_test.go`：

```go
package doctor

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidatePortRange(t *testing.T) {
	if err := validatePortRange(20000, 30000); err != nil {
		t.Fatalf("valid range rejected: %v", err)
	}
	cases := [][2]int{{0, 100}, {30000, 20000}, {1024, 1024}, {1000, 70000}}
	for _, c := range cases {
		if err := validatePortRange(c[0], c[1]); err == nil {
			t.Fatalf("range %d-%d should fail", c[0], c[1])
		}
	}
}

func TestCheckDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := checkDirectory(dir); err != nil {
		t.Fatalf("existing dir rejected: %v", err)
	}
	if err := checkDirectory(filepath.Join(dir, "missing")); err == nil {
		t.Fatalf("missing dir should fail")
	}
	f := filepath.Join(dir, "file")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkDirectory(f); err == nil {
		t.Fatalf("file path should fail")
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/doctor -v`
Expected: FAIL，包不存在。

- [ ] **Step 3: 实现 doctor**

`internal/doctor/doctor.go`：

```go
package doctor

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"syscall"

	"github.com/decimo/awd-arena/internal/config"
	"github.com/decimo/awd-arena/internal/store"
)

type Check struct {
	Name string
	Err  error
}

func Run(ctx context.Context, cfg config.Config, out io.Writer) int {
	checks := Checks(ctx, cfg)
	failed := 0
	for _, c := range checks {
		if c.Err != nil {
			failed++
			fmt.Fprintf(out, "[FAIL] %s: %v\n", c.Name, c.Err)
			continue
		}
		fmt.Fprintf(out, "[ OK ] %s\n", c.Name)
	}
	if failed > 0 {
		fmt.Fprintf(out, "\n%d 项检查失败\n", failed)
		return 1
	}
	fmt.Fprintln(out, "\n全部检查通过")
	return 0
}

func Checks(ctx context.Context, cfg config.Config) []Check {
	return []Check{
		{Name: "config", Err: nil},
		{Name: "database", Err: checkDatabase(ctx, cfg.DatabaseURL)},
		{Name: "checker directory", Err: checkDirectory(cfg.CheckerDir)},
		{Name: "port range", Err: validatePortRange(cfg.PortRangeStart, cfg.PortRangeEnd)},
		{Name: "docker socket", Err: checkDockerSocket()},
		{Name: "disk space", Err: checkDisk(cfg.UploadDir)},
	}
}

func checkDatabase(ctx context.Context, dsn string) error {
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	return pool.Ping(ctx)
}

func checkDirectory(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", path)
	}
	return nil
}

func validatePortRange(start, end int) error {
	if start < 1024 || end > 65535 || start >= end {
		return fmt.Errorf("invalid range %d-%d", start, end)
	}
	return nil
}

func checkDockerSocket() error {
	host := os.Getenv("DOCKER_HOST")
	if host == "" {
		host = "unix:///var/run/docker.sock"
	}
	u, err := url.Parse(host)
	if err != nil {
		return err
	}
	if u.Scheme != "unix" {
		return fmt.Errorf("only unix:// docker socket is supported in M0, got %s", host)
	}
	info, err := os.Stat(u.Path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("%s is not a socket", u.Path)
	}
	return nil
}

func checkDisk(path string) error {
	target := path
	if _, err := os.Stat(target); err != nil {
		target = "."
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(target, &st); err != nil {
		return err
	}
	free := st.Bavail * uint64(st.Bsize)
	if free < 500*1024*1024 {
		return fmt.Errorf("less than 500MB free at %s", target)
	}
	return nil
}
```

- [ ] **Step 4: 运行测试**

Run: `go test ./internal/doctor -v`
Expected: PASS。

- [ ] **Step 5: 接入 `platform doctor` 子命令**

`cmd/server/main.go` 的 `main` 开头加入：

```go
	if len(os.Args) > 1 && os.Args[1] == "doctor" {
		cfg, err := config.Load()
		if err != nil {
			fmt.Fprintf(os.Stderr, "配置无效: %v\n", err)
			os.Exit(1)
		}
		os.Exit(doctor.Run(context.Background(), cfg, os.Stdout))
	}
```

并补 import `fmt` 与 `doctor` 包。

Run:

```bash
set -a && . ./.env && set +a
go run ./cmd/server doctor
```

Expected: 在开发机上输出各项检查结果；缺 Docker socket 时对应项 FAIL，其余通过。

- [ ] **Step 6: 提交**

Run:

```bash
git add internal/doctor cmd/server/main.go
git commit -m "feat: add platform doctor self-check"
```

---

### Task 13: CI、冒烟脚本与 M0 验收

**Files:**
- Create: `.github/workflows/ci.yml`
- Create: `.golangci.yml`
- Create: `scripts/smoke.sh`
- Modify: `Makefile`
- Create: `README.md`

**Interfaces:**
- Consumes: 全部 M0 接口
- Produces: `make ci` 一键检查；`scripts/smoke.sh` 端到端冒烟

- [ ] **Step 1: 写 CI 工作流**

`.github/workflows/ci.yml`：

```yaml
name: ci

on:
  push:
  pull_request:

jobs:
  test:
    runs-on: ubuntu-latest
    services:
      postgres:
        image: postgres:16-alpine
        env:
          POSTGRES_USER: arena
          POSTGRES_PASSWORD: arena
          POSTGRES_DB: arena
        ports:
          - 5432:5432
        options: >-
          --health-cmd "pg_isready -U arena -d arena"
          --health-interval 5s
          --health-timeout 5s
          --health-retries 20
    env:
      TEST_DATABASE_URL: postgres://arena:arena@localhost:5432/arena?sslmode=disable
      DATABASE_URL: postgres://arena:arena@localhost:5432/arena?sslmode=disable
      SECRET_KEY: 0123456789abcdef0123456789abcdef
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version: "1.23"
      - uses: pnpm/action-setup@v4
        with:
          version: 9
      - uses: actions/setup-node@v4
        with:
          node-version: 22
          cache: pnpm
          cache-dependency-path: web/pnpm-lock.yaml
      - name: Go vet
        run: go vet ./...
      - name: golangci-lint
        uses: golangci/golangci-lint-action@v6
        with:
          version: latest
      - name: Go test
        run: go test -p 1 ./... -race
      - name: Install web deps
        run: pnpm -C web install --frozen-lockfile
      - name: Web test
        run: pnpm -C web test
      - name: Web build
        run: pnpm -C web build
      - name: Go build
        run: go build ./...
```

`.golangci.yml`：

```yaml
run:
  timeout: 5m
linters:
  disable:
    - errcheck
  enable:
    - govet
    - staticcheck
    - unused
    - ineffassign
```

- [ ] **Step 2: 写冒烟脚本**

`scripts/smoke.sh`：

```bash
#!/usr/bin/env bash
set -euo pipefail

BASE="${BASE:-http://localhost:8080}"
TOKEN="${ADMIN_BOOTSTRAP_TOKEN:-smoke-token}"
USER="${SMOKE_USER:-admin}"
PASS="${SMOKE_PASS:-smoke-password-123}"
COOKIE_JAR="$(mktemp)"
trap 'rm -f "$COOKIE_JAR"' EXIT

echo "1. healthz"
curl -fsS "$BASE/healthz" | grep -q '"status":"ok"'

echo "2. setup status"
curl -fsS "$BASE/api/setup/status" | grep -q 'needs_setup'

echo "3. setup admin"
curl -fsS -X POST "$BASE/api/setup" \
  -H 'Content-Type: application/json' \
  -d "{\"token\":\"$TOKEN\",\"username\":\"$USER\",\"password\":\"$PASS\"}" \
  | grep -q "$USER"

echo "4. login"
curl -fsS -c "$COOKIE_JAR" -X POST "$BASE/api/auth/login" \
  -H 'Content-Type: application/json' \
  -d "{\"username\":\"$USER\",\"password\":\"$PASS\"}" \
  | grep -q '"csrf_token"'

echo "5. me"
curl -fsS -b "$COOKIE_JAR" "$BASE/api/auth/me" | grep -q "$USER"

echo "smoke ok"
```

Run:

```bash
chmod +x scripts/smoke.sh
```

- [ ] **Step 3: 更新 Makefile**

```makefile
.PHONY: dev api web test build lint generate ci smoke

dev: api

api:
	go run ./cmd/server

web:
	pnpm -C web dev

test:
	go test -p 1 ./...
	pnpm -C web test

build:
	pnpm -C web build
	go build -o bin/platform ./cmd/server

lint:
	golangci-lint run

generate:
	$(shell go env GOPATH)/bin/sqlc generate

ci: generate lint test build

smoke:
	BASE=http://localhost:8080 ./scripts/smoke.sh
```

- [ ] **Step 4: 写 README**

`README.md`：

````markdown
# AWD Arena

现代化 AWD CTF 赛事平台（开发中，当前为 M0 基础与认证）。

## 本地开发

```bash
docker compose -f deploy/docker-compose.dev.yml up -d
cp .env.example .env
# 修改 SECRET_KEY 与 ADMIN_BOOTSTRAP_TOKEN
set -a && . ./.env && set +a
make api
# 另一个终端
make web
```

打开 `http://localhost:5173/setup` 完成初始化，然后登录 `/login`。

## 检查

```bash
make ci
make smoke
```

设计文档见 `docs/superpowers/specs/`，实施计划见 `docs/superpowers/plans/`。
````

- [ ] **Step 5: 运行完整检查**

Run:

```bash
make generate
go vet ./...
TEST_DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable' go test -p 1 ./... -race
pnpm -C web test
pnpm -C web build
go build ./...
```

Expected: 全部通过。

- [ ] **Step 6: 端到端冒烟**

确保 `deploy/docker-compose.dev.yml` 的 PostgreSQL 在运行，并使用一个全新数据库（或清空数据）启动服务：

```bash
docker compose -f deploy/docker-compose.dev.yml down -v
docker compose -f deploy/docker-compose.dev.yml up -d
export DATABASE_URL='postgres://arena:arena@localhost:5432/arena?sslmode=disable'
export SECRET_KEY='0123456789abcdef0123456789abcdef'
export ADMIN_BOOTSTRAP_TOKEN='smoke-token'
export PUBLIC_BASE_URL='http://localhost:8080'
export APP_ENV='development'
go run ./cmd/server &
SERVER_PID=$!
sleep 2
./scripts/smoke.sh
kill "$SERVER_PID"
```

Expected: 输出 `smoke ok`。

- [ ] **Step 7: 提交**

Run:

```bash
git add .github .golangci.yml scripts Makefile README.md
git commit -m "chore: add CI, smoke test, and project README"
```

---

## M0 验收清单

- [ ] `make ci` 通过（fmt/lint、Go 测试、前端测试、构建）。
- [ ] `go test -p 1 ./...` 在设置 `TEST_DATABASE_URL` 后全部通过；未设置时 DB 测试跳过而不是失败。
- [ ] 全新数据库启动后，`/setup` 用 `ADMIN_BOOTSTRAP_TOKEN` 创建管理员成功；再次调用返回 409。
- [ ] 登录成功设置 HttpOnly Cookie；生产环境 `Secure=true`；登出后 `/api/auth/me` 返回 401。
- [ ] 连续 10 次错误密码后账号锁定；伪造 `X-Forwarded-For` 不能绕过登录限流。
- [ ] 普通用户访问 `/api/admin/users` 返回 403；最后一个平台管理员不能被禁用。
- [ ] 过期、已登出、被禁用的会话访问受保护接口分别返回 401/401/403。
- [ ] 未知前端路由返回 `index.html`；未知 `/api/*` 返回 JSON 404；缺失静态资源返回 404。
- [ ] `platform doctor` 能报告数据库、Checker 目录、端口段、Docker socket 与磁盘状态。
- [ ] `scripts/smoke.sh` 在全新数据库上输出 `smoke ok`。

## Spec Coverage（本计划）

| Spec 章节 | M0 覆盖 | 后续计划 |
|---|---|---|
| 3 角色 | 平台管理员/普通用户、RBAC 中间件 | M1 增加赛事角色与队伍角色 |
| 4 赛事生命周期 | 无 | 计划 2 |
| 5 总体架构 | Go 进程、Postgres、Compose、内嵌 SPA | 计划 2 接 Docker |
| 7 数据模型 | users/sessions/audit_logs/settings | 计划 2 起逐批增加 |
| 8 AWD 机制 | 无 | 计划 3 |
| 9 Checker | 无 | 计划 3 |
| 10 API | auth/setup/admin users | 后续计划扩展 |
| 11 前端 | 登录、初始化、管理壳、设计基调 | 后续计划补全 |
| 12 安全 | 密码、会话、CSRF、Origin、限流、审计 | 后续计划补容器安全 |
| 13 部署 | Compose、Caddy、doctor、TLS 入口 | 后续计划加靶机卷 |
| 14 测试 | 单测、集成、前端单测、冒烟 | 后续计划加 E2E/压测 |
| 15 里程碑 | M0 | 计划 2–4 |

## Review Focus Coverage

| Review Focus | 覆盖任务 | 测试 |
|---|---|---|
| 会话过期/登出/禁用 | Task 5、Task 6 | `TestMeRejectsExpiredAndDisabled`、`TestLogoutInvalidatesSession`、`TestCSRFProtect` |
| 并发初始化 | Task 8 | `TestSetupConcurrentOnlyOneAdmin` |
| 用户名大小写 | Task 3、Task 7 | `TestCreateAndGetUser`、`TestRegisterAndCaseInsensitiveDuplicate` |
| 伪造 XFF 绕过限流 | Task 6 | `TestLoginIgnoresSpoofedForwardedForByDefault` |
| SPA 回退边界 | Task 11 | `TestSPAFallbackAndAPI404`、`TestServeIndexAndAssets` |
| Cookie 安全属性 | Task 1 | `TestLoadProductionCookieSecure` |
