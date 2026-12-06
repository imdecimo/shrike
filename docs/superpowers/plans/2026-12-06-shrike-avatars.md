# 选手头像与上传基础设施 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 登录用户可上传/移除头像，头像出现在顶部、账号设置、队伍成员和管理端用户列表；同时建立可复用的本地图片上传、校验、重编码与静态访问基础设施。

**Architecture:** 新增 `internal/avatar` 负责解码/尺寸校验/PNG 重编码/原子落盘；`users.avatar_path` 保存相对路径；`/api/account/avatar` 处理上传与删除，`/uploads/*` 提供只读静态访问；`avatar_url` 注入 me/登录/注册/成员/用户列表。前端新增 `Avatar` 组件与 `/account/profile` 页面，其余位置复用组件。

**Tech Stack:** Go 标准库 `image`/`image/png`/`image/jpeg`、chi、sqlc、pgx；React + TanStack Query/Router、Vitest、Testing Library。

**Spec:** `docs/superpowers/specs/2026-12-06-shrike-avatars-design.md`

## Global Constraints

- 文件 ≤ 2MB；请求体上限 3MB；只接受 PNG/JPEG；宽高 32–1024；先 `DecodeConfig` 再 `Decode`。
- 落盘统一重编码为 PNG（保留 alpha、去元数据），文件名 `avatars/<32位随机hex>.png`。
- 上传/删除必须登录并走现有 CSRF；`/uploads/*` 只读、无目录列表、`X-Content-Type-Options: nosniff`。
- 替换头像先写新文件成功再删旧文件；删除头像幂等，无头像也返回 204。
- 不新增第三方图片库；不改变现有登录/队伍/用户管理接口语义，只增加 `avatar_url`。
- `pnpm -C web test`、`pnpm -C web build`、`go test ./...` 必须通过；lint 不新增错误。

## Review Focus

1. **解压炸弹/超大文件**：2MB 的 PNG 可解压成巨大位图；必须先 `DecodeConfig` 校验尺寸，再完整解码。
2. **路径穿越**：删除旧头像时 `avatar_path` 只能位于 `avatars/` 下，`../` 必须拒绝。
3. **失败保留旧头像**：新文件写失败时数据库和旧文件不能变。
4. **未授权访问**：上传/删除必须 401/403；`/uploads/` 不能列目录。
5. **字段兼容**：旧客户端/旧 fixture 忽略 `avatar_url`，前端类型用可选字段，后端始终返回 `null` 或字符串。

---

### Task 1: 头像存储包、迁移与上传接口

**Files:**
- Create: `internal/store/migrations/000008_user_avatars.up.sql`
- Create: `internal/store/migrations/000008_user_avatars.down.sql`
- Modify: `internal/store/schema.sql`（users 表加 `avatar_path`）
- Create: `internal/avatar/avatar.go`
- Test: `internal/avatar/avatar_test.go`
- Create: `internal/httpapi/avatar.go`
- Test: `internal/httpapi/avatar_test.go`
- Modify: `internal/store/queries/users.sql`（`UpdateUserAvatar`）
- Modify: `internal/store/db/*`（`sqlc generate`）
- Modify: `internal/httpapi/router.go`（`/uploads/*`、`/account/avatar`）
- Modify: `internal/httpapi/auth_me.go`、`auth_login.go`、`auth_register.go`（返回 `avatar_url`）

**Interfaces:**
- `avatar.Save(dir string, src io.Reader) (relPath string, err error)`
- `avatar.Remove(dir, relPath string) error`
- `avatar.ErrTooLarge`、`avatar.ErrUnsupported`、`avatar.ErrDimensions`
- `POST /api/account/avatar` → `201 {"avatar_url": string}`
- `DELETE /api/account/avatar` → `204`
- `avatarURL(path pgtype.Text) any`（内部辅助，返回 `nil` 或 `/uploads/...`）

- [ ] **Step 1: 写迁移与 schema**

```sql
-- 000008_user_avatars.up.sql
ALTER TABLE users ADD COLUMN avatar_path TEXT;
```

```sql
-- 000008_user_avatars.down.sql
ALTER TABLE users DROP COLUMN avatar_path;
```

在 `internal/store/schema.sql` 的 `users` 表定义中，`password_hash` 后加 `avatar_path TEXT,`。

- [ ] **Step 2: 写 avatar 包的失败测试**

```go
// internal/avatar/avatar_test.go
package avatar

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSavePNGAndRemove(t *testing.T) {
	dir := t.TempDir()
	rel, err := Save(dir, bytes.NewReader(pngBytes(t, 64, 64)))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if filepath.Ext(rel) != ".png" || filepath.Dir(rel) != "avatars" {
		t.Fatalf("rel = %q", rel)
	}
	if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
		t.Fatalf("stat: %v", err)
	}
	if err := Remove(dir, rel); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, rel)); !os.IsNotExist(err) {
		t.Fatalf("file still exists")
	}
}

func TestSaveRejects(t *testing.T) {
	dir := t.TempDir()
	if _, err := Save(dir, bytes.NewReader(bytes.Repeat([]byte("x"), MaxUploadBytes+1))); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("too large err = %v", err)
	}
	if _, err := Save(dir, bytes.NewReader([]byte("not an image"))); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported err = %v", err)
	}
	small := pngBytes(t, 8, 8)
	if _, err := Save(dir, bytes.NewReader(small)); !errors.Is(err, ErrDimensions) {
		t.Fatalf("small dimension err = %v", err)
	}
	if _, err := Save(dir, bytes.NewReader(pngBytes(t, 2048, 2048))); !errors.Is(err, ErrDimensions) {
		t.Fatalf("large dimension err = %v", err)
	}
}

func TestSaveJPEGProducesPNG(t *testing.T) {
	dir := t.TempDir()
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	rel, err := Save(dir, bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("Save jpeg: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, rel))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
		t.Fatalf("stored file is not png: %v", err)
	}
}

func TestRemoveRejectsTraversal(t *testing.T) {
	if err := Remove(t.TempDir(), "../etc/passwd"); err == nil {
		t.Fatal("traversal must fail")
	}
}
```

- [ ] **Step 3: 运行测试确认失败**

Run: `go test ./internal/avatar -run TestSave -count=1`
Expected: FAIL，包/函数不存在。

- [ ] **Step 4: 实现 avatar 包**

```go
package avatar

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	MaxUploadBytes = 2 << 20
	MinDimension   = 32
	MaxDimension   = 1024
)

var (
	ErrTooLarge     = errors.New("avatar: file too large")
	ErrUnsupported  = errors.New("avatar: unsupported image")
	ErrDimensions   = errors.New("avatar: dimensions out of range")
)

func Save(dir string, src io.Reader) (string, error) {
	raw, err := io.ReadAll(io.LimitReader(src, MaxUploadBytes+1))
	if err != nil {
		return "", err
	}
	if len(raw) > MaxUploadBytes {
		return "", ErrTooLarge
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return "", ErrUnsupported
	}
	if cfg.Width < MinDimension || cfg.Height < MinDimension ||
		cfg.Width > MaxDimension || cfg.Height > MaxDimension {
		return "", ErrDimensions
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", ErrUnsupported
	}
	nameBytes := make([]byte, 16)
	if _, err := rand.Read(nameBytes); err != nil {
		return "", err
	}
	rel := filepath.Join("avatars", hex.EncodeToString(nameBytes)+".png")
	abs := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(abs), ".avatar-*.png")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if err := png.Encode(tmp, img); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), abs); err != nil {
		return "", err
	}
	return rel, nil
}

func Remove(dir, rel string) error {
	clean := filepath.Clean(rel)
	if clean != rel || strings.HasPrefix(clean, "..") || !strings.HasPrefix(clean, "avatars"+string(filepath.Separator)) {
		return fmt.Errorf("avatar: invalid path %q", rel)
	}
	return os.Remove(filepath.Join(dir, clean))
}
```

- [ ] **Step 5: 运行 avatar 测试**

Run: `go test ./internal/avatar -count=1`
Expected: PASS。

- [ ] **Step 6: 加 sqlc 查询并生成**

```sql
-- internal/store/queries/users.sql
-- name: UpdateUserAvatar :exec
UPDATE users SET avatar_path = $2, updated_at = now() WHERE id = $1;
```

Run: `make generate`
Expected: `internal/store/db/users.sql.go` 出现 `UpdateUserAvatar`。

- [ ] **Step 7: 写上传接口的失败测试**

```go
// internal/httpapi/avatar_test.go
func TestAvatarRequiresSession(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development", UploadDir: t.TempDir()}, Pool: pool, Queries: q})
	body := newMultipart(t, "avatar.png", pngBytes(t, 64, 64))
	rec := doSessionRequest(t, h, http.MethodPost, "/api/account/avatar", body, "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestAvatarUploadAndDelete(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	dir := t.TempDir()
	token, csrf, user := newTestUserSession(t, pool, q, "alice", "user")
	h := New(Deps{Cfg: config.Config{AppEnv: "development", UploadDir: dir}, Pool: pool, Queries: q})

	rec := doSessionRequest(t, h, http.MethodPost, "/api/account/avatar", newMultipart(t, "a.png", pngBytes(t, 64, 64)), token, csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload status = %d body = %s", rec.Code, rec.Body.String())
	}
	var up struct{ AvatarURL string `json:"avatar_url"` }
	json.Unmarshal(rec.Body.Bytes(), &up)
	if up.AvatarURL == "" {
		t.Fatal("missing avatar_url")
	}
	if _, err := os.Stat(filepath.Join(dir, "avatars", filepath.Base(up.AvatarURL))); err != nil {
		t.Fatalf("file missing: %v", err)
	}
	me := doSessionRequest(t, h, http.MethodGet, "/api/auth/me", nil, token, "")
	if !strings.Contains(me.Body.String(), filepath.Base(up.AvatarURL)) {
		t.Fatalf("me missing avatar: %s", me.Body.String())
	}
	rec = doSessionRequest(t, h, http.MethodDelete, "/api/account/avatar", nil, token, csrf)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d", rec.Code)
	}
	if _, err := q.GetUserByID(context.Background(), user.ID); err != nil {
		t.Fatal(err)
	}
}
```

`newMultipart`/`pngBytes` 放测试文件内（`newTestUserSession` 已存在于 `admin_users_test.go`）：

```go
func newMultipartRequest(t *testing.T, method, path string, name string, raw []byte, token, csrf string) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, err := w.CreateFormFile("file", name)
	if err != nil { t.Fatal(err) }
	if _, err := fw.Write(raw); err != nil { t.Fatal(err) }
	if err := w.Close(); err != nil { t.Fatal(err) }
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	if csrf != "" { req.Header.Set("X-CSRF-Token", csrf) }
	if token != "" { req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token}) }
	return req
}
```

上传测试用 `rec := httptest.NewRecorder(); h.ServeHTTP(rec, newMultipartRequest(...))`，不要复用只设置 JSON Content-Type 的 `doSessionRequest`。

- [ ] **Step 8: 实现 handler、静态访问与路由**

```go
// internal/httpapi/avatar.go
func (h *Handlers) uploadAvatar(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, avatar.MaxUploadBytes+(1<<20))
	if err := r.ParseMultipartForm(avatar.MaxUploadBytes + (1 << 20)); err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "图片不能超过 2MB")
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "缺少图片文件")
		return
	}
	defer file.Close()
	rel, err := avatar.Save(h.cfg.UploadDir, file)
	switch {
	case errors.Is(err, avatar.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "图片不能超过 2MB")
		return
	case errors.Is(err, avatar.ErrUnsupported):
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media", "只支持 PNG 或 JPEG")
		return
	case errors.Is(err, avatar.ErrDimensions):
		writeError(w, http.StatusBadRequest, "bad_dimensions", "图片边长需在 32–1024 之间")
		return
	case err != nil:
		h.log.Error("save avatar failed", "error", err, "user_id", su.UserID)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	old, err := h.q.GetUserByID(r.Context(), su.UserID)
	if err != nil {
		_ = avatar.Remove(h.cfg.UploadDir, rel)
		writeError(w, http.StatusUnauthorized, "unauthenticated", "账号不存在")
		return
	}
	if err := h.q.UpdateUserAvatar(r.Context(), db.UpdateUserAvatarParams{ID: su.UserID, AvatarPath: pgtype.Text{String: rel, Valid: true}}); err != nil {
		h.log.Error("update avatar failed", "error", err, "user_id", su.UserID)
		_ = avatar.Remove(h.cfg.UploadDir, rel)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if old.AvatarPath.Valid && old.AvatarPath.String != "" {
		if err := avatar.Remove(h.cfg.UploadDir, old.AvatarPath.String); err != nil {
			h.log.Warn("remove old avatar failed", "error", err, "user_id", su.UserID)
		}
	}
	h.audit(r, &su.UserID, "account.avatar.updated", "user", strconv.FormatInt(su.UserID, 10), map[string]string{"path": rel})
	writeJSON(w, http.StatusCreated, map[string]string{"avatar_url": "/uploads/" + rel})
}

func (h *Handlers) deleteAvatar(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	user, err := h.q.GetUserByID(r.Context(), su.UserID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "账号不存在")
		return
	}
	if err := h.q.UpdateUserAvatar(r.Context(), db.UpdateUserAvatarParams{ID: su.UserID, AvatarPath: pgtype.Text{}}); err != nil {
		h.log.Error("clear avatar failed", "error", err, "user_id", su.UserID)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if user.AvatarPath.Valid && user.AvatarPath.String != "" {
		if err := avatar.Remove(h.cfg.UploadDir, user.AvatarPath.String); err != nil {
			h.log.Warn("remove avatar file failed", "error", err, "user_id", su.UserID)
		}
	}
	h.audit(r, &su.UserID, "account.avatar.deleted", "user", strconv.FormatInt(su.UserID, 10), nil)
	w.WriteHeader(http.StatusNoContent)
}
```

静态访问：

```go
func uploadsHandler(dir string) http.Handler {
	fs := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/uploads/" || strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		http.StripPrefix("/uploads/", fs).ServeHTTP(w, r)
	})
}
```

路由（`r.Route("/api")` 之外）：

```go
r.Handle("/uploads/*", uploadsHandler(deps.Cfg.UploadDir))
```

`/api` 内：

```go
r.Post("/account/avatar", h.requireSession(h.uploadAvatar))
r.Delete("/account/avatar", h.requireSession(h.deleteAvatar))
```

`me`、`login`、`register` 的 user map 加 `"avatar_url": avatarURL(user.AvatarPath)`；me 先 `GetUserByID(su.UserID)` 取头像路径。

- [ ] **Step 9: 跑后端测试**

Run: `TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' go test ./internal/avatar ./internal/httpapi -count=1`
Expected: PASS。

- [ ] **Step 10: 提交**

```bash
git add internal/avatar internal/httpapi/avatar.go internal/httpapi/avatar_test.go internal/httpapi/router.go internal/httpapi/auth_me.go internal/httpapi/auth_login.go internal/httpapi/auth_register.go internal/store
git commit -m "feat: add avatar upload and storage"
```

---

### Task 2: 头像字段进入成员与用户列表

**Files:**
- Modify: `internal/store/queries/teams.sql`（`ListTeamMembers` 加 `u.avatar_path`）
- Modify: `internal/store/queries/users.sql`（`ListUsers` 加 `avatar_path`）
- Modify: `internal/store/db/*`（`sqlc generate`）
- Modify: `internal/httpapi/teams.go`（`teamMemberResponse` 加 `avatar_url`）
- Modify: `internal/httpapi/admin_users.go`（`adminUserRow` 加 `avatar_url`）
- Test: `internal/httpapi/avatar_test.go`（追加列表断言）

**Interfaces:**
- Consumes: Task 1 的 `avatarURL(pgtype.Text) any`。
- Produces: `GET /api/teams/{id}/members` 每项 `avatar_url`；`GET /api/admin/users` 每项 `avatar_url`。

- [ ] **Step 1: 改查询并生成**

```sql
-- teams.sql ListTeamMembers
SELECT m.team_id, m.user_id, u.username, u.avatar_path, m.role, m.created_at
FROM team_members m JOIN users u ON u.id=m.user_id
WHERE m.team_id=$1 ORDER BY m.role, u.username;

-- users.sql ListUsers
SELECT id, username, global_role, disabled, avatar_path, created_at FROM users ORDER BY id;
```

Run: `make generate`

- [ ] **Step 2: 写失败测试**

在 `avatar_test.go` 上传头像后，创建队伍并加入该用户，断言：

```go
rec := doSessionRequest(t, h, http.MethodGet, "/api/teams/"+strconv.FormatInt(teamID,10)+"/members", nil, token, "")
if !strings.Contains(rec.Body.String(), "/uploads/avatars/") {
	t.Fatalf("members missing avatar: %s", rec.Body.String())
}
rec = doSessionRequest(t, h, http.MethodGet, "/api/admin/users", nil, adminToken, "")
if !strings.Contains(rec.Body.String(), "/uploads/avatars/") {
	t.Fatalf("admin users missing avatar: %s", rec.Body.String())
}
```

- [ ] **Step 3: 更新响应映射**

```go
type teamMemberResponse struct {
	UserID    int64  `json:"user_id"`
	Username  string `json:"username"`
	AvatarURL any    `json:"avatar_url"`
	Role      string `json:"role"`
}
// append: AvatarURL: avatarURL(row.AvatarPath)
```

```go
type adminUserRow struct {
	// ... existing
	AvatarURL any `json:"avatar_url"`
}
// append: AvatarURL: avatarURL(row.AvatarPath)
```

- [ ] **Step 4: 跑测试**

Run: `TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' go test ./internal/httpapi -run 'TestAvatar|TestAdminListsUsers|TestTeam' -count=1`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/store internal/httpapi/teams.go internal/httpapi/admin_users.go internal/httpapi/avatar_test.go
git commit -m "feat: expose avatar in team and user lists"
```

---

### Task 3: 前端 Avatar 组件、上传 API 与账号设置页

**Files:**
- Create: `web/src/components/Avatar.tsx`
- Test: `web/src/components/Avatar.test.tsx`
- Modify: `web/src/lib/api.ts`（FormData 不设 JSON Content-Type）
- Test: `web/src/lib/api.test.ts`（追加 FormData 用例）
- Modify: `web/src/lib/account.ts`（`uploadAvatar`/`removeAvatar`）
- Create: `web/src/pages/ProfilePage.tsx`
- Test: `web/src/pages/ProfilePage.test.tsx`
- Modify: `web/src/lib/auth.tsx`（`Me.user.avatar_url?: string | null`）
- Modify: `web/src/lib/types.ts`（`TeamMember`/`AdminUser` 加可选 `avatar_url`）
- Modify: `web/src/router.tsx`（`/account/profile`）
- Modify: `web/src/components/AppShell.tsx`（头像 + 账号设置入口）

**Interfaces:**
- `Avatar({ username, avatarUrl, size })`，`size: 'sm'|'md'|'lg'`。
- `accountApi.uploadAvatar(file: File) => Promise<{ avatar_url: string }>`
- `accountApi.removeAvatar() => Promise<void>`

- [ ] **Step 1: 写 Avatar 测试**

```tsx
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { Avatar } from './Avatar'

afterEach(cleanup)

describe('Avatar', () => {
  it('falls back to the first initial', () => {
    render(<Avatar username="alice" avatarUrl={null} />)
    expect(screen.getByText('A')).toBeInTheDocument()
  })
  it('renders the image when a URL is present', () => {
    render(<Avatar username="alice" avatarUrl="/uploads/avatars/a.png" />)
    const img = screen.getByRole('img', { name: 'alice 的头像' })
    expect(img).toHaveAttribute('src', '/uploads/avatars/a.png')
  })
})
```

- [ ] **Step 2: 实现 Avatar**

```tsx
const sizes = { sm: 'h-7 w-7 text-xs', md: 'h-10 w-10 text-sm', lg: 'h-16 w-16 text-lg' }

export function Avatar({ username, avatarUrl, size = 'md' }: {
  username: string
  avatarUrl?: string | null
  size?: keyof typeof sizes
}) {
  if (avatarUrl) {
    return <img src={avatarUrl} alt={`${username} 的头像`} className={`${sizes[size]} shrink-0 rounded-full border border-white/10 object-cover`} />
  }
  const colors = ['bg-cyan-500/20 text-cyan-200', 'bg-emerald-500/20 text-emerald-200', 'bg-amber-500/20 text-amber-200', 'bg-rose-500/20 text-rose-200']
  let hash = 0
  for (const ch of username) hash = (hash * 31 + ch.charCodeAt(0)) >>> 0
  return <span className={`${sizes[size]} ${colors[hash % colors.length]} inline-flex shrink-0 items-center justify-center rounded-full border border-white/10 font-medium uppercase`}>{username.slice(0, 1)}</span>
}
```

- [ ] **Step 3: 支持 FormData 上传**

`api.ts` 的 `request` 中改为：

```ts
if (init.body && !(init.body instanceof FormData) && !headers.has('Content-Type')) {
  headers.set('Content-Type', 'application/json')
}
```

`account.ts`：

```ts
uploadAvatar: (file: File) => {
  const form = new FormData()
  form.set('file', file)
  return api<{ avatar_url: string }>('/account/avatar', { method: 'POST', body: form })
},
removeAvatar: () => api<void>('/account/avatar', { method: 'DELETE' }),
```

- [ ] **Step 4: 写 ProfilePage 测试**

```tsx
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ProfilePage } from './ProfilePage'

afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.unstubAllGlobals() })

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })

it('uploads and removes an avatar', async () => {
  let avatar: string | null = null
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    if (url === '/api/auth/me') return json({ user: { id: 1, username: 'alice', role: 'user', avatar_url: avatar }, csrf_token: 'c' })
    if (url === '/api/account/avatar' && init?.method === 'POST') {
      avatar = '/uploads/avatars/a.png'
      return json({ avatar_url: avatar }, 201)
    }
    if (url === '/api/account/avatar' && init?.method === 'DELETE') {
      avatar = null
      return new Response(null, { status: 204 })
    }
    return new Response('not found', { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  render(<QueryClientProvider client={qc}><ProfilePage /></QueryClientProvider>)

  expect(await screen.findByText('A')).toBeInTheDocument()
  const file = new File([new Uint8Array([1, 2, 3])], 'a.png', { type: 'image/png' })
  fireEvent.change(screen.getByLabelText('选择头像'), { target: { files: [file] } })
  fireEvent.click(screen.getByRole('button', { name: '上传头像' }))
  expect(await screen.findByRole('img', { name: 'alice 的头像' })).toBeInTheDocument()
  expect((fetchMock.mock.calls.find(([u]) => String(u) === '/api/account/avatar')?.[1] as RequestInit).body).toBeInstanceOf(FormData)

  fireEvent.click(screen.getByRole('button', { name: '移除头像' }))
  await waitFor(() => expect(screen.queryByRole('img', { name: 'alice 的头像' })).toBeNull())
  expect(await screen.findByText('A')).toBeInTheDocument()
})
```

`ProfilePage` 的输入框加 `aria-label="选择头像"`，上传/移除按钮文案与断言一致。

- [ ] **Step 5: 实现 ProfilePage 与路由/顶部入口**

ProfilePage：`useMe()`、`Avatar size="lg"`、`<input type="file" accept="image/png,image/jpeg">`、上传/移除 mutation、`queryClient.invalidateQueries({queryKey:['me']})`，错误用 `ApiError.message`。

路由：

```tsx
const profileRoute = createRoute({ getParentRoute: () => rootRoute, path: '/account/profile', component: ProfilePage })
```

`AppShell` 顶部用户区：

```tsx
<Link to="/account/profile" className="flex items-center gap-2">
  <Avatar username={me.data.user.username} avatarUrl={me.data.user.avatar_url} size="sm" />
  <span>{me.data.user.username}</span>
</Link>
```

保留「修改密码」「退出登录」。

- [ ] **Step 6: 跑测试与构建**

Run: `pnpm -C web exec vitest run src/components/Avatar.test.tsx src/pages/ProfilePage.test.tsx src/lib/api.test.ts src/components/AppShell.test.tsx`
Expected: PASS。
Run: `pnpm -C web test && pnpm -C web build`
Expected: PASS。

- [ ] **Step 7: 提交**

```bash
git add web/src
git commit -m "feat: add avatar component and profile page"
```

---

### Task 4: 队伍成员与管理端用户列表展示头像

**Files:**
- Modify: `web/src/pages/play/PlayTeamPage.tsx:213-225`
- Modify: `web/src/pages/admin/UsersPage.tsx:171-195`
- Modify: `web/src/lib/types.ts`（若 Task 3 未完成）
- Test: `web/src/pages/play/PlayTeamPage.test.tsx`
- Test: `web/src/pages/admin/UsersPage.test.tsx`

**Interfaces:**
- Consumes: `Avatar` 组件；`TeamMember.avatar_url`、`AdminUser.avatar_url`。

- [ ] **Step 1: 更新测试 fixture 与断言**

`PlayTeamPage.test.tsx` 的 members fixture 加 `avatar_url: '/uploads/avatars/m.png'`，断言 `getByRole('img', { name: 'alice 的头像' })`；`UsersPage.test.tsx` 的 USERS fixture 加 `avatar_url: null`，断言用户名旁有首字母头像。

- [ ] **Step 2: 渲染头像**

成员行：

```tsx
<div className="flex items-center gap-2">
  <Avatar username={member.username} avatarUrl={member.avatar_url} size="sm" />
  <span>{member.username}</span>
  <span className="ml-2 text-xs text-slate-500">{member.role === 'captain' ? '队长' : '队员'}</span>
</div>
```

用户表：在用户名前加 `<Avatar username={user.username} avatarUrl={user.avatar_url} size="sm" />`（同一单元格内 flex）。

- [ ] **Step 3: 跑测试与构建**

Run: `pnpm -C web exec vitest run src/pages/play/PlayTeamPage.test.tsx src/pages/admin/UsersPage.test.tsx`
Expected: PASS。
Run: `pnpm -C web test && pnpm -C web build`
Expected: PASS。

- [ ] **Step 4: 提交**

```bash
git add web/src
git commit -m "feat: show avatars in team and user lists"
```

---

### Task 5: 全量验证与部署

**Files:** 无仓库改动。

- [ ] **Step 1: 全量验证**

```bash
go build ./...
go vet ./...
gofmt -l internal cmd
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' go test ./... -count=1
pnpm -C web test
pnpm -C web build
pnpm -C web lint
```

Expected: 全绿；lint 允许既有 9 个 warning，不得新增错误。

- [ ] **Step 2: 构建镜像并部署到 192.168.239.92**

```bash
cd /home/decimo/awd_platform/shrike
pnpm -C web build
CGO_ENABLED=0 go build -trimpath -o /tmp/shrike-avatar/platform ./cmd/server
printf 'FROM shrike:m2\nCOPY platform /platform\n' > /tmp/shrike-avatar/Dockerfile
cd /tmp/shrike-avatar && docker build -q -t shrike-platform:latest .
docker save shrike-platform:latest | gzip -1 | ssh aurora@192.168.239.92 'gunzip | docker load'
ssh aurora@192.168.239.92 'cd ~/shrike/deploy && docker compose -p shrike -f docker-compose.yml -f docker-compose.override.yml up -d --no-build --force-recreate platform'
```

- [ ] **Step 3: 远端验收**

1. 登录后打开 `/account/profile`，上传一张 PNG，确认顶部与 `/play/team` 成员列表出现头像。
2. `curl -I http://192.168.239.92/uploads/avatars/<file>.png` 返回 200 且 `X-Content-Type-Options: nosniff`。
3. 上传文本文件返回 415；上传 >2MB 返回 413；未登录 POST 返回 401。
4. 删除头像后 `avatar_url` 为 null，文件不可访问。

- [ ] **Step 4: 报告**

在最终回复列出：迁移版本、接口、展示位置、测试结果、部署 URL 与手工验收结果。不伪造浏览器结果；未实际点击的项只报告 HTTP/测试证据。
