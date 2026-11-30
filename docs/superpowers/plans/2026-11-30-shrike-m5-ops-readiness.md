# Shrike M5 运维就绪 Implementation Plan (Plan 5A：审计、导出、备份与部署文档)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 让平台具备办赛后的运维闭环：审计可按赛事查看，成绩/提交/审计可导出，数据库与上传目录可备份恢复，部署与容量有可执行文档。

**Architecture:** 复用现有 `audit_logs` 表与事件审计写入；新增两个审计查询和三个事件级 CSV 导出端点（服务端生成、导出动作写审计）；管理端在赛事详情页加「审计」页签与导出按钮。备份用 `deploy/backup.sh`（`pg_dump` + 上传目录归档 + 校验和 + 保留策略），恢复流程写入 `docs/backup-restore.md`；`platform doctor` 增加迁移版本与备份目录检查。

**Tech Stack:** Go 1.23、chi v5、pgx v5、sqlc、PostgreSQL 16、`encoding/csv`；React 19、TanStack Query、Tailwind 4；Bash（备份脚本）。

**Spec:** `docs/superpowers/specs/2026-11-28-shrike-design.md`（§12 审计、§13 部署与运维、§14 测试与验收、§15 M5）

## Plan Series

| 计划 | 内容 |
|---|---|
| 已完成 M0–M3 | 基座、赛事配置、Docker 编排、回合/Flag/计分 |
| 已完成 4A/4B | 实时后端与大屏、选手端、运维台 |
| **本计划 5A** | M5 的审计、导出、备份恢复、doctor、部署与容量文档 |
| 5B | 反作弊告警、安全加固、Playwright E2E、k6 压测 |
| 6 | 演练赛验收（10 队 × 2 靶机 × 3 回合）与交付 |

## Global Constraints

- Go 1.23+；module `github.com/decimo/shrike`；PostgreSQL 16；sqlc 输入 `internal/store/schema.sql` 与迁移保持同步。
- 导出端点：`GET /api/admin/events/:id/export/{scores,submissions,audit}.csv`；`Content-Type: text/csv; charset=utf-8`，文件带 UTF-8 BOM（Excel 中文兼容），`Content-Disposition: attachment`。
- 导出与审计读取只允许该赛事的 `platform_admin`/`admin`/`referee`；全局审计（不带 `event_id`）只允许 `platform_admin`。每次导出写 `event.exported` 审计，含 `kind` 与行数。
- 任何导出/审计响应不得包含 Flag 明文或 `flag_hash`；审计 `detail` 原样输出 JSON，但其中已有的敏感字段由写审计的调用方负责不写入。
- 备份脚本必须在 `--dry-run` 下只打印命令、不做任何写入；真实执行失败时非零退出，不留下半个文件。
- 备份保留默认 14 天，`BACKUP_DIR` 可覆盖；恢复流程必须可在文档中按顺序执行。
- 数据库测试 `TEST_DATABASE_URL` 未设置时 `t.Skip`；`go test -p 1`；一个任务一个 Conventional Commit。

## Review Focus

1. **审计范围**：event staff 只能看到本赛事审计；不带 `event_id` 的查询只有 platform_admin 能拿到；翻页不跳行、不重复。测试在 Task 1/2。
2. **导出不泄漏**：CSV 不包含 Flag 明文/哈希；非 staff 403；导出动作本身出现在审计里。测试在 Task 3/4。
3. **备份可恢复**：`--dry-run` 不写文件、真实执行产出 `db-*.sql.gz` 与 `uploads-*.tar.gz` 且 `gzip -t` 通过；恢复文档的每一步都能在开发库上照做。测试在 Task 5。
4. **版本漂移**：doctor 能发现“数据库迁移落后/脏”，而不是只 ping 通。测试在 Task 6。
5. **文档可执行**：部署文档里的环境变量、端口、容量估算与 compose 实际配置一致；README 链接可达。测试在 Task 7/8。

---

### Task 1: 审计查询与 API

**Files:**
- Modify: `internal/store/queries/audit.sql`
- Generate: `internal/store/db/*.sql.go`
- Create: `internal/httpapi/audit.go`
- Test: `internal/httpapi/audit_test.go`
- Modify: `internal/httpapi/router.go`

**Interfaces:**
- Produces:
  - `ListEventAuditLogs(event_id, action, before_id, limit)` → 行含 `actor_username`
  - `ListAuditLogs(action, before_id, limit)`（全局，platform_admin）
  - `GET /api/admin/audit?event_id=&action=&before_id=&limit=` → `{entries: [...], next_before_id: number|null}`
- Consumes: `requireEventRole`、`sessionFrom`、`audit_logs`/`users`。

- [ ] **Step 1: 写失败测试**

`internal/httpapi/audit_test.go`：

```go
package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"testing"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

type auditEnv struct {
	h          http.Handler
	pool       *pgxpool.Pool
	eventID    int64
	adminToken string
	refToken   string
	playerTok  string
}

func newAuditEnv(t *testing.T) auditEnv {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status) VALUES ('audit','screen-audit','finished') RETURNING id`,
	).Scan(&eventID); err != nil {
		t.Fatalf("event: %v", err)
	}
	adminTok, _, adminID := newTestUserSession(t, pool, q, "boss", "platform_admin")
	refTok, _, refID := newTestUserSession(t, pool, q, "ref", "user")
	playerTok, _, _ := newTestUserSession(t, pool, q, "player", "user")
	if _, err := pool.Exec(ctx,
		`INSERT INTO event_staff (event_id,user_id,role) VALUES ($1,$2,'referee')`, eventID, refID); err != nil {
		t.Fatalf("staff: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO audit_logs (actor_user_id,event_id,action,target_type,target_id,detail,ip)
		 VALUES ($1,$2,'event.status_changed','event',$3,'{"from":"running"}','127.0.0.1')`,
		adminID, eventID, "7"); err != nil {
		t.Fatalf("audit: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO audit_logs (actor_user_id,event_id,action,detail,ip)
		 VALUES ($1,$2,'score.adjusted','{"points":5}','10.0.0.1')`, adminID, eventID); err != nil {
		t.Fatalf("audit2: %v", err)
	}
	return auditEnv{h: h, pool: pool, eventID: eventID, adminToken: adminTok, refToken: refTok, playerTok: playerTok}
}

func (e auditEnv) get(t *testing.T, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func TestEventAuditScopedToEvent(t *testing.T) {
	env := newAuditEnv(t)
	path := "/api/admin/audit?event_id=" + strconv.FormatInt(env.eventID, 10)
	rec := env.get(t, path, env.refToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("referee audit = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Entries []auditEntryView `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Entries) != 2 {
		t.Fatalf("entries = %+v", body.Entries)
	}
	if body.Entries[0].ActorUsername != "boss" || body.Entries[0].Action != "score.adjusted" {
		t.Fatalf("newest first = %+v", body.Entries[0])
	}
	if _, leaked := body.Entries[0].Detail["points"]; !leaked {
		t.Fatalf("detail not passed through: %+v", body.Entries[0].Detail)
	}
	if rec := env.get(t, path, env.playerTok); rec.Code != http.StatusForbidden {
		t.Fatalf("player audit = %d, want 403", rec.Code)
	}
}

func TestGlobalAuditRequiresPlatformAdmin(t *testing.T) {
	env := newAuditEnv(t)
	rec := env.get(t, "/api/admin/audit", env.refToken)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("referee global audit = %d, want 403", rec.Code)
	}
	rec = env.get(t, "/api/admin/audit", env.adminToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin global audit = %d: %s", rec.Code, rec.Body.String())
	}
}
```

（imports 需含 `net/http/httptest`、`strconv`、`pgxpool`。）

- [ ] **Step 2: 运行测试确认失败**

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run 'TestEventAudit|TestGlobalAudit' -v
```

Expected: FAIL（`undefined: auditEntryView`、路由 404）。

- [ ] **Step 3: 查询**

`internal/store/queries/audit.sql` 追加：

```sql
-- name: ListEventAuditLogs :many
SELECT a.id, a.actor_user_id, COALESCE(u.username, '') AS actor_username,
       a.event_id, a.action, COALESCE(a.target_type, '') AS target_type,
       COALESCE(a.target_id, '') AS target_id, a.detail, a.ip, a.created_at
FROM audit_logs a
LEFT JOIN users u ON u.id = a.actor_user_id
WHERE a.event_id = sqlc.arg(event_id)
  AND (sqlc.arg(action)::text = '' OR a.action = sqlc.arg(action))
  AND (sqlc.arg(before_id)::bigint = 0 OR a.id < sqlc.arg(before_id))
ORDER BY a.id DESC
LIMIT sqlc.arg(row_limit);

-- name: ListAuditLogs :many
SELECT a.id, a.actor_user_id, COALESCE(u.username, '') AS actor_username,
       a.event_id, a.action, COALESCE(a.target_type, '') AS target_type,
       COALESCE(a.target_id, '') AS target_id, a.detail, a.ip, a.created_at
FROM audit_logs a
LEFT JOIN users u ON u.id = a.actor_user_id
WHERE (sqlc.arg(action)::text = '' OR a.action = sqlc.arg(action))
  AND (sqlc.arg(before_id)::bigint = 0 OR a.id < sqlc.arg(before_id))
ORDER BY a.id DESC
LIMIT sqlc.arg(row_limit);
```

Run `make generate`.

- [ ] **Step 4: 实现 API**

`internal/httpapi/audit.go`：

```go
package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

type auditEntryView struct {
	ID            int64           `json:"id"`
	ActorUserID   *int64          `json:"actor_user_id"`
	ActorUsername string          `json:"actor_username"`
	EventID       *int64          `json:"event_id"`
	Action        string          `json:"action"`
	TargetType    string          `json:"target_type"`
	TargetID      string          `json:"target_id"`
	Detail        json.RawMessage `json:"detail"`
	IP            string          `json:"ip"`
	CreatedAt     time.Time       `json:"created_at"`
}

func actorID(v pgtype.Int8) *int64 {
	if !v.Valid {
		return nil
	}
	id := v.Int64
	return &id
}

func eventIDPtr(v pgtype.Int8) *int64 {
	if !v.Valid {
		return nil
	}
	id := v.Int64
	return &id
}

func (h *Handlers) auditLog(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 200 {
			writeError(w, http.StatusBadRequest, "bad_limit", "limit 需在 1–200")
			return
		}
		limit = parsed
	}
	beforeID, _ := strconv.ParseInt(r.URL.Query().Get("before_id"), 10, 64)
	action := r.URL.Query().Get("action")

	rawEvent := r.URL.Query().Get("event_id")
	if rawEvent == "" {
		su, _ := sessionFrom(r.Context())
		if su.Role != "platform_admin" {
			writeError(w, http.StatusForbidden, "forbidden", "只有平台管理员可以查看全局审计")
			return
		}
		rows, err := h.q.ListAuditLogs(r.Context(), db.ListAuditLogsParams{
			Action: action, BeforeID: beforeID, RowLimit: int32(limit),
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		out := make([]auditEntryView, 0, len(rows))
		for _, row := range rows {
			out = append(out, auditEntryView{
				ID: row.ID, ActorUserID: actorID(row.ActorUserID), ActorUsername: row.ActorUsername,
				EventID: eventIDPtr(row.EventID), Action: row.Action,
				TargetType: row.TargetType, TargetID: row.TargetID,
				Detail: json.RawMessage(row.Detail), IP: row.Ip, CreatedAt: row.CreatedAt.Time,
			})
		}
		writeAuditPage(w, out, limit)
		return
	}

	eventID, err := strconv.ParseInt(rawEvent, 10, 64)
	if err != nil || eventID <= 0 {
		writeError(w, http.StatusBadRequest, "bad_event_id", "赛事 ID 不合法")
		return
	}
	if !h.requireEventRole(w, r, eventID, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	if !h.requireEventExists(w, r, eventID) {
		return
	}
	rows, err := h.q.ListEventAuditLogs(r.Context(), db.ListEventAuditLogsParams{
		EventID: eventID, Action: action, BeforeID: beforeID, RowLimit: int32(limit),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]auditEntryView, 0, len(rows))
	for _, row := range rows {
		out = append(out, auditEntryView{
			ID: row.ID, ActorUserID: actorID(row.ActorUserID), ActorUsername: row.ActorUsername,
			EventID: eventIDPtr(row.EventID), Action: row.Action,
			TargetType: row.TargetType, TargetID: row.TargetID,
			Detail: json.RawMessage(row.Detail), IP: row.Ip, CreatedAt: row.CreatedAt.Time,
		})
	}
	writeAuditPage(w, out, limit)
}

func writeAuditPage(w http.ResponseWriter, entries []auditEntryView, limit int) {
	var next *int64
	if len(entries) == limit && len(entries) > 0 {
		id := entries[len(entries)-1].ID
		next = &id
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries, "next_before_id": next})
}
```

（`sqlc.arg(...)` 会生成 `Action`/`BeforeID`/`RowLimit` 字段；若实际生成名不同，按 `make generate` 调整调用处，保持 SQL 与语义不变。）

- [ ] **Step 5: 路由**

`router.go` `/admin` 组内：

```go
			r.Get("/audit", h.requireSession(h.auditLog))
```

- [ ] **Step 6: 运行测试**

```bash
make generate
go build ./...
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run 'TestEventAudit|TestGlobalAudit' -v
```

Expected: PASS。

- [ ] **Step 7: 提交**

```bash
git add internal/store internal/httpapi
git commit -m "feat: add scoped audit log API"
```

---

### Task 2: 审计页签

**Files:**
- Modify: `web/src/lib/types.ts`
- Modify: `web/src/lib/console.ts`
- Create: `web/src/pages/admin/AuditPanel.tsx`
- Test: `web/src/pages/admin/AuditPanel.test.tsx`
- Modify: `web/src/pages/admin/EventTabs.tsx`
- Modify: `web/src/pages/admin/EventDetailPage.tsx`

**Interfaces:**
- 类型 `AuditEntry`：`{id, actor_user_id, actor_username, event_id, action, target_type, target_id, detail, ip, created_at}`
- `consoleApi.audit(eventId, {action?, beforeId?, limit?})` → `{entries, next_before_id}`
- `AuditPanel({eventId})`：动作过滤 + 表格 + 加载更多。

- [ ] **Step 1: 写失败测试**

`web/src/pages/admin/AuditPanel.test.tsx`：

```tsx
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup } from '@testing-library/react'
import { consoleApi } from '@/lib/console'
import { AuditPanel } from './AuditPanel'

vi.mock('@/lib/console', () => ({ consoleApi: { audit: vi.fn() } }))

function renderPanel() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <AuditPanel eventId={7} />
    </QueryClientProvider>,
  )
}

describe('AuditPanel', () => {
  afterEach(cleanup)

  it('renders entries and filters by action', async () => {
    vi.mocked(consoleApi.audit).mockResolvedValue({
      entries: [
        {
          id: 2, actor_user_id: 1, actor_username: 'boss', event_id: 7,
          action: 'score.adjusted', target_type: 'event', target_id: '7',
          detail: { points: 5 }, ip: '10.0.0.1', created_at: '2026-11-30T10:00:00Z',
        },
      ],
      next_before_id: null,
    })
    renderPanel()
    expect(await screen.findByText('score.adjusted')).toBeInTheDocument()
    expect(screen.getByText('boss')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('动作过滤'), { target: { value: 'score.' } })
    fireEvent.click(screen.getByRole('button', { name: '查询' }))
    await waitFor(() =>
      expect(consoleApi.audit).toHaveBeenLastCalledWith(7, { action: 'score.', beforeId: 0, limit: 50 }),
    )
  })

  it('loads the next page with before_id', async () => {
    vi.mocked(consoleApi.audit)
      .mockResolvedValueOnce({
        entries: [{ id: 10, actor_user_id: null, actor_username: '', event_id: 7, action: 'a', target_type: '', target_id: '', detail: {}, ip: '', created_at: '' }],
        next_before_id: 10,
      })
      .mockResolvedValueOnce({ entries: [], next_before_id: null })
    renderPanel()
    fireEvent.click(await screen.findByRole('button', { name: '加载更多' }))
    await waitFor(() =>
      expect(consoleApi.audit).toHaveBeenLastCalledWith(7, { action: '', beforeId: 10, limit: 50 }),
    )
  })
})
```

- [ ] **Step 2: 运行测试确认失败**

```bash
pnpm -C web test -- AuditPanel
```

Expected: FAIL（组件不存在）。

- [ ] **Step 3: 类型与客户端**

`web/src/lib/types.ts` 追加：

```ts
export type AuditEntry = {
  id: number
  actor_user_id: number | null
  actor_username: string
  event_id: number | null
  action: string
  target_type: string
  target_id: string
  detail: Record<string, unknown>
  ip: string
  created_at: string
}
```

`web/src/lib/console.ts` 追加：

```ts
  audit: (eventId: number, params: { action?: string; beforeId?: number; limit?: number }) => {
    const query = new URLSearchParams({
      event_id: String(eventId),
      action: params.action ?? '',
      before_id: String(params.beforeId ?? 0),
      limit: String(params.limit ?? 50),
    })
    return api<{ entries: AuditEntry[]; next_before_id: number | null }>(`/admin/audit?${query.toString()}`)
  },
```

并在 import 中加 `AuditEntry`。

- [ ] **Step 4: 实现页签**

`web/src/pages/admin/AuditPanel.tsx`：

```tsx
import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { consoleApi } from '@/lib/console'
import type { AuditEntry } from '@/lib/types'

function detailText(entry: AuditEntry): string {
  const raw = JSON.stringify(entry.detail ?? {})
  return raw.length > 80 ? `${raw.slice(0, 77)}…` : raw
}

export function AuditPanel({ eventId }: { eventId: number }) {
  const [actionDraft, setActionDraft] = useState('')
  const [filters, setFilters] = useState({ action: '', beforeId: 0 })
  const [pages, setPages] = useState<AuditEntry[]>([])

  const query = useQuery({
    queryKey: ['audit', eventId, filters],
    queryFn: () => consoleApi.audit(eventId, { action: filters.action, beforeId: filters.beforeId, limit: 50 }),
    retry: false,
  })

  const entries = [...pages, ...(query.data?.entries ?? [])]
  const next = query.data?.next_before_id ?? null

  return (
    <Card>
      <CardHeader className="gap-3 sm:flex-row sm:items-end sm:justify-between">
        <CardTitle>审计日志</CardTitle>
        <div className="flex items-end gap-2">
          <div className="space-y-1">
            <Label htmlFor="audit-action">动作过滤</Label>
            <Input
              id="audit-action"
              value={actionDraft}
              onChange={(e) => setActionDraft(e.target.value)}
              placeholder="例如 score."
            />
          </div>
          <Button
            onClick={() => {
              setPages([])
              setFilters({ action: actionDraft.trim(), beforeId: 0 })
            }}
          >
            查询
          </Button>
        </div>
      </CardHeader>
      <CardContent className="space-y-3">
        {query.isError ? <p className="text-sm text-red-400">审计加载失败，请重试。</p> : null}
        <div className="overflow-x-auto">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>时间</TableHead>
                <TableHead>操作者</TableHead>
                <TableHead>动作</TableHead>
                <TableHead>对象</TableHead>
                <TableHead>IP</TableHead>
                <TableHead>详情</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {entries.map((entry) => (
                <TableRow key={entry.id}>
                  <TableCell>{entry.created_at}</TableCell>
                  <TableCell>{entry.actor_username || '—'}</TableCell>
                  <TableCell className="font-mono text-xs">{entry.action}</TableCell>
                  <TableCell className="text-xs">
                    {entry.target_type}{entry.target_id ? `#${entry.target_id}` : ''}
                  </TableCell>
                  <TableCell className="text-xs">{entry.ip}</TableCell>
                  <TableCell className="max-w-[20rem] truncate text-xs" title={JSON.stringify(entry.detail)}>
                    {detailText(entry)}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
        {entries.length === 0 && !query.isLoading ? (
          <p className="text-sm text-slate-500">没有匹配的审计记录。</p>
        ) : null}
        {next !== null ? (
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              setPages(entries)
              setFilters((current) => ({ ...current, beforeId: next }))
            }}
          >
            加载更多
          </Button>
        ) : null}
      </CardContent>
    </Card>
  )
}
```

- [ ] **Step 5: 接入赛事详情**

`EventTabs.tsx`：`TabKey` 加 `'audit'`，`tabItems` 加 `{ key: 'audit', label: '审计' }`，props 加 `auditPanel?: ReactNode`，渲染 `auditPanel`。

`EventDetailPage.tsx`：

```tsx
import { AuditPanel } from './AuditPanel'
...
        auditPanel={<AuditPanel eventId={event.id} />}
```

- [ ] **Step 6: 运行测试**

```bash
pnpm -C web test -- AuditPanel EventTabs
pnpm -C web build
```

Expected: PASS。

- [ ] **Step 7: 提交**

```bash
git add web/src
git commit -m "feat: add audit tab"
```

---

### Task 3: CSV 导出端点

**Files:**
- Modify: `internal/store/queries/flag_submissions.sql`
- Generate: `internal/store/db/*.sql.go`
- Create: `internal/httpapi/export.go`
- Test: `internal/httpapi/export_test.go`
- Modify: `internal/httpapi/router.go`

**Interfaces:**
- Produces:
  - `GET /api/admin/events/:id/export/scores.csv`
  - `GET /api/admin/events/:id/export/submissions.csv`
  - `GET /api/admin/events/:id/export/audit.csv`
  - 每个端点写 `event.exported` 审计（`kind`, `rows`），返回带 UTF-8 BOM 的 CSV。
- Consumes: `ListLatestSnapshots`、`ListEventAuditLogs`、新增 `ListSubmissionsForExport`、`requireEventRole`、`auditEvent`。

- [ ] **Step 1: 写失败测试**

`internal/httpapi/export_test.go`：

```go
package httpapi

import (
	"context"
	"encoding/csv"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExportScoresCSV(t *testing.T) {
	env := newScoresEnv(t)
	rec := env.get("/api/admin/events/"+itoa(env.eventID)+"/export/scores.csv", env.adminToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("content-type = %q", ct)
	}
	body := strings.TrimPrefix(rec.Body.String(), "\ufeff")
	rows, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("csv: %v", err)
	}
	if len(rows) != 2 { // header + Blue
		t.Fatalf("rows = %d: %v", len(rows), rows)
	}
	if rows[0][0] != "rank" || rows[1][2] != "Blue" {
		t.Fatalf("csv = %v", rows)
	}
	var action string
	if err := env.pool.QueryRow(context.Background(),
		`SELECT action FROM audit_logs WHERE event_id=$1 AND action='event.exported'`, env.eventID).Scan(&action); err != nil {
		t.Fatalf("export audit: %v", err)
	}
}

func TestExportSubmissionsAndAuditDoNotLeakFlags(t *testing.T) {
	env := newPlayerEnv(t)
	// red 提交 blue 的 flag，产生一条有效提交。
	rec := postJSONCSRF(t, env.h, "/api/submissions", env.redTok, env.redCSRF, map[string]any{"flag": env.blueFlag})
	if rec.Code != http.StatusCreated {
		t.Fatalf("submit = %d: %s", rec.Code, rec.Body.String())
	}
	rec = env.get(t, "/api/admin/events/"+itoa(env.eventID)+"/export/submissions.csv", env.blueTok)
	// blue 是普通队员，导出必须 403。
	if rec.Code != http.StatusForbidden {
		t.Fatalf("player export = %d, want 403", rec.Code)
	}
	adminTok, _, _ := newTestUserSession(t, env.pool, env.q, "adminx", "platform_admin")
	rec = env.get(t, "/api/admin/events/"+itoa(env.eventID)+"/export/submissions.csv", adminTok)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin export = %d: %s", rec.Code, rec.Body.String())
	}
	if containsFold(rec.Body.String(), "flag{") || containsFold(rec.Body.String(), "flag_hash") {
		t.Fatalf("submissions export leaked flags: %s", rec.Body.String())
	}
	rec = env.get(t, "/api/admin/events/"+itoa(env.eventID)+"/export/audit.csv", adminTok)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "event.exported") {
		t.Fatalf("audit export = %d: %s", rec.Code, rec.Body.String())
	}
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }
```

（`playerEnv.get(t, path, token)` 已存在；`scoresEnv.get(path, token)` 不含 `t`。`strconv` 加入 imports。）

- [ ] **Step 2: 运行测试确认失败**

```bash
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run 'TestExport' -v
```

Expected: FAIL（路由 404）。

- [ ] **Step 3: 导出查询**

`internal/store/queries/flag_submissions.sql` 追加：

```sql
-- name: ListSubmissionsForExport :many
SELECT s.id, r.seq AS round_seq, st.name AS submitter_team_name,
       vt.name AS victim_team_name, tg.name AS target_name,
       s.points, s.created_at
FROM flag_submissions s
JOIN rounds r ON r.id = s.round_id
JOIN teams st ON st.id = s.submitter_team_id
JOIN gameboxes g ON g.id = s.victim_gamebox_id
JOIN teams vt ON vt.id = g.team_id
JOIN targets tg ON tg.id = g.target_id
WHERE s.event_id = $1 AND s.is_valid
ORDER BY s.created_at, s.id;
```

Run `make generate`.

- [ ] **Step 4: 实现端点**

`internal/httpapi/export.go`：

```go
package httpapi

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/decimo/shrike/internal/store/db"
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func writeCSV(w http.ResponseWriter, filename string, header []string, rows [][]string) {
	var buf bytes.Buffer
	buf.Write(utf8BOM)
	writer := csv.NewWriter(&buf)
	_ = writer.Write(header)
	_ = writer.WriteAll(rows)
	writer.Flush()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (h *Handlers) exportScores(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	rows, err := h.q.ListLatestSnapshots(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Rank != rows[j].Rank {
			return rows[i].Rank < rows[j].Rank
		}
		return rows[i].TeamID < rows[j].TeamID
	})
	out := make([][]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, []string{
			strconv.Itoa(int(row.Rank)), strconv.FormatInt(row.TeamID, 10), row.TeamName,
			strconv.Itoa(int(row.AttackPoints)), strconv.Itoa(int(row.DefensePoints)),
			strconv.Itoa(int(row.AdjustmentPoints)), strconv.Itoa(int(row.RoundTotal)),
			strconv.Itoa(int(row.CumulativeTotal)), row.LastScoreAt.Time.UTC().Format(time.RFC3339),
		})
	}
	h.exportAudit(r, id, "scores", len(out))
	writeCSV(w, fmt.Sprintf("scores-%d.csv", id),
		[]string{"rank", "team_id", "team_name", "attack_points", "defense_points", "adjustment_points", "round_total", "cumulative_total", "last_score_at"},
		out)
}

func (h *Handlers) exportSubmissions(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	rows, err := h.q.ListSubmissionsForExport(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([][]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, []string{
			strconv.FormatInt(row.ID, 10), strconv.Itoa(int(row.RoundSeq)),
			row.SubmitterTeamName, row.VictimTeamName, row.TargetName,
			strconv.Itoa(int(row.Points)), row.CreatedAt.Time.UTC().Format(time.RFC3339),
		})
	}
	h.exportAudit(r, id, "submissions", len(out))
	writeCSV(w, fmt.Sprintf("submissions-%d.csv", id),
		[]string{"id", "round_seq", "submitter_team", "victim_team", "target", "points", "created_at"}, out)
}

func (h *Handlers) exportAuditCSV(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	rows, err := h.q.ListEventAuditLogs(r.Context(), db.ListEventAuditLogsParams{
		EventID: id, Action: "", BeforeID: 0, RowLimit: 10000,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([][]string, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i]
		out = append(out, []string{
			strconv.FormatInt(row.ID, 10), row.CreatedAt.Time.UTC().Format(time.RFC3339),
			row.ActorUsername, row.Action, row.TargetType, row.TargetID,
			row.Ip, string(row.Detail),
		})
	}
	h.exportAudit(r, id, "audit", len(out))
	writeCSV(w, fmt.Sprintf("audit-%d.csv", id),
		[]string{"id", "created_at", "actor", "action", "target_type", "target_id", "ip", "detail"}, out)
}

func (h *Handlers) exportAudit(r *http.Request, eventID int64, kind string, rows int) {
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, eventID, "event.exported", map[string]any{"kind": kind, "rows": rows})
}
```

（实际 imports 为 `bytes/encoding/csv/fmt/net/http/sort/strconv/time` 与 `internal/store/db`。）

- [ ] **Step 5: 路由**

`router.go` `/admin` 组内：

```go
			r.Get("/events/{id}/export/scores.csv", h.requireSession(h.exportScores))
			r.Get("/events/{id}/export/submissions.csv", h.requireSession(h.exportSubmissions))
			r.Get("/events/{id}/export/audit.csv", h.requireSession(h.exportAuditCSV))
```

- [ ] **Step 6: 运行测试**

```bash
make generate
go build ./...
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 ./internal/httpapi -run 'TestExport' -v
```

Expected: PASS。

- [ ] **Step 7: 提交**

```bash
git add internal
git commit -m "feat: add CSV exports for scores, submissions and audit"
```

---

### Task 4: 导出按钮

**Files:**
- Create: `web/src/lib/export.ts`
- Test: `web/src/lib/export.test.ts`
- Create: `web/src/pages/admin/ExportButtons.tsx`
- Test: `web/src/pages/admin/ExportButtons.test.tsx`
- Modify: `web/src/pages/admin/EventDetailPage.tsx`

**Interfaces:**
- `exportApi.scores/submissions/audit(eventId)` → `Promise<string>`（CSV 文本）
- `ExportButtons({eventId})`：三个下载按钮，失败显示 `ApiError.message`。

- [ ] **Step 1: 写失败测试**

`web/src/pages/admin/ExportButtons.test.tsx`：

```tsx
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup } from '@testing-library/react'
import { exportApi } from '@/lib/export'
import { downloadText } from '@/lib/download'
import { ExportButtons } from './ExportButtons'

vi.mock('@/lib/export', () => ({
  exportApi: { scores: vi.fn(), submissions: vi.fn(), audit: vi.fn() },
}))
vi.mock('@/lib/download', () => ({ downloadText: vi.fn() }))

describe('ExportButtons', () => {
  afterEach(cleanup)

  it('downloads scores as CSV', async () => {
    vi.mocked(exportApi.scores).mockResolvedValue('rank,team\n1,Blue\n')
    render(<ExportButtons eventId={7} />)
    fireEvent.click(screen.getByRole('button', { name: '导出成绩' }))
    await waitFor(() => expect(exportApi.scores).toHaveBeenCalledWith(7))
    expect(downloadText).toHaveBeenCalledWith('scores-7.csv', 'rank,team\n1,Blue\n')
  })

  it('shows the backend error when export fails', async () => {
    vi.mocked(exportApi.audit).mockRejectedValue(new Error('服务器错误'))
    render(<ExportButtons eventId={7} />)
    fireEvent.click(screen.getByRole('button', { name: '导出审计' }))
    expect(await screen.findByText('服务器错误')).toBeInTheDocument()
  })
})
```

`web/src/lib/export.test.ts`：

```ts
import { afterEach, describe, expect, it, vi } from 'vitest'
import { exportApi } from './export'

describe('exportApi', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('fetches the submissions CSV path', async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response('a,b\n', { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)
    await exportApi.submissions(7)
    expect(fetchMock.mock.calls[0][0]).toBe('/api/admin/events/7/export/submissions.csv')
  })
})
```

- [ ] **Step 2: 运行测试确认失败**

```bash
pnpm -C web test -- ExportButtons export
```

Expected: FAIL（模块不存在）。

- [ ] **Step 3: 客户端与组件**

`web/src/lib/export.ts`：

```ts
import { apiText } from './api'

export const exportApi = {
  scores: (eventId: number) => apiText(`/admin/events/${eventId}/export/scores.csv`),
  submissions: (eventId: number) => apiText(`/admin/events/${eventId}/export/submissions.csv`),
  audit: (eventId: number) => apiText(`/admin/events/${eventId}/export/audit.csv`),
}
```

`web/src/pages/admin/ExportButtons.tsx`：

```tsx
import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { downloadText } from '@/lib/download'
import { exportApi } from '@/lib/export'

type Kind = 'scores' | 'submissions' | 'audit'

const labels: Record<Kind, string> = {
  scores: '导出成绩',
  submissions: '导出提交',
  audit: '导出审计',
}

export function ExportButtons({ eventId }: { eventId: number }) {
  const [pending, setPending] = useState<Kind | null>(null)
  const [error, setError] = useState('')

  const run = async (kind: Kind) => {
    setPending(kind)
    setError('')
    try {
      const text = await exportApi[kind](eventId)
      downloadText(`${kind}-${eventId}.csv`, text)
    } catch (err) {
      setError(err instanceof Error ? err.message : '导出失败，请稍后重试。')
    } finally {
      setPending(null)
    }
  }

  return (
    <div className="flex flex-wrap items-center gap-2">
      {(Object.keys(labels) as Kind[]).map((kind) => (
        <Button
          key={kind}
          variant="outline"
          size="sm"
          disabled={pending !== null}
          onClick={() => void run(kind)}
        >
          {pending === kind ? '导出中…' : labels[kind]}
        </Button>
      ))}
      {error ? <span className="text-sm text-red-400">{error}</span> : null}
    </div>
  )
}
```

- [ ] **Step 4: 接入赛事详情**

`EventDetailPage.tsx` 在标题右侧（生命周期卡片之前）加入：

```tsx
import { ExportButtons } from './ExportButtons'
...
          <ExportButtons eventId={event.id} />
```

放在标题与状态徽章同一行的容器里，仅 staff 可见（赛事详情本身已按 staff 鉴权，`eventQuery` 403 会提前返回）。

- [ ] **Step 5: 运行测试**

```bash
pnpm -C web test -- ExportButtons export
pnpm -C web build
```

Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add web/src
git commit -m "feat: add CSV export buttons"
```

---

### Task 5: 备份脚本与恢复文档

**Files:**
- Create: `deploy/backup.sh`（可执行）
- Create: `docs/backup-restore.md`
- Modify: `README.md`（链接到备份文档）

**Interfaces:**
- `deploy/backup.sh [--dry-run]`；环境变量 `COMPOSE_FILE`、`BACKUP_DIR`、`RETENTION_DAYS`。
- 产出：`db-<ts>.sql.gz`、`uploads-<ts>.tar.gz`、`manifest-<ts>.sha256`；`--dry-run` 只打印命令。

- [ ] **Step 1: 写脚本**

`deploy/backup.sh`：

```bash
#!/usr/bin/env bash
# 备份 Shrike 的 PostgreSQL 与上传目录。
# 用法：deploy/backup.sh [--dry-run]
#   COMPOSE_FILE     compose 文件路径（默认 deploy/docker-compose.yml）
#   BACKUP_DIR       备份目录（默认 ./backups）
#   RETENTION_DAYS   保留天数（默认 14）
set -euo pipefail

COMPOSE_FILE=${COMPOSE_FILE:-deploy/docker-compose.yml}
BACKUP_DIR=${BACKUP_DIR:-./backups}
RETENTION_DAYS=${RETENTION_DAYS:-14}
DRY_RUN=0
if [ "${1:-}" = "--dry-run" ]; then
  DRY_RUN=1
fi

ts=$(date +%Y%m%d-%H%M%S)
db_file="$BACKUP_DIR/db-$ts.sql.gz"
uploads_file="$BACKUP_DIR/uploads-$ts.tar.gz"
manifest="$BACKUP_DIR/manifest-$ts.sha256"

db_cmd=(docker compose -f "$COMPOSE_FILE" exec -T postgres pg_dump -U shrike --no-owner --no-privileges shrike)
uploads_cmd=(docker compose -f "$COMPOSE_FILE" exec -T platform tar -C /data -czf - uploads)

if [ "$DRY_RUN" = 1 ]; then
  echo "DRY-RUN: mkdir -p $BACKUP_DIR"
  printf 'DRY-RUN: %q ' "${db_cmd[@]}"
  echo "| gzip > $db_file"
  printf 'DRY-RUN: %q ' "${uploads_cmd[@]}"
  echo "> $uploads_file"
  echo "DRY-RUN: (cd $BACKUP_DIR && sha256sum $(basename "$db_file") $(basename "$uploads_file") > $(basename "$manifest"))"
  echo "DRY-RUN: find $BACKUP_DIR -type f -mtime +$RETENTION_DAYS -delete"
  exit 0
fi

mkdir -p "$BACKUP_DIR"

# 先写临时文件再改名，失败时不留下半个备份。
"${db_cmd[@]}" | gzip > "$db_file.tmp"
gzip -t "$db_file.tmp"
mv "$db_file.tmp" "$db_file"

"${uploads_cmd[@]}" > "$uploads_file.tmp"
mv "$uploads_file.tmp" "$uploads_file"

(
  cd "$BACKUP_DIR"
  sha256sum "$(basename "$db_file")" "$(basename "$uploads_file")" > "$(basename "$manifest")"
)

find "$BACKUP_DIR" -type f -mtime +"$RETENTION_DAYS" -delete
echo "backup complete: $db_file $uploads_file"
```

```bash
chmod +x deploy/backup.sh
```

- [ ] **Step 2: 写恢复文档**

`docs/backup-restore.md`：

```markdown
# 备份与恢复

## 备份

```bash
COMPOSE_FILE=deploy/docker-compose.yml BACKUP_DIR=/srv/shrike/backups \
  deploy/backup.sh
```

产物：

- `db-<ts>.sql.gz`：`pg_dump` 的纯 SQL，已用 `gzip -t` 校验。
- `uploads-<ts>.tar.gz`：平台容器 `/data/uploads` 的归档。
- `manifest-<ts>.sha256`：两个归档的校验和。

保留策略：`RETENTION_DAYS`（默认 14）天前的文件会被删除。建议把 `BACKUP_DIR` 放到独立磁盘并纳入主机级异地备份。

## 恢复

恢复会覆盖当前数据库与上传目录。先停平台，避免恢复过程中有写入：

```bash
docker compose -f deploy/docker-compose.yml stop platform caddy
```

1. 校验归档：

```bash
cd /srv/shrike/backups
sha256sum -c manifest-<ts>.sha256
gzip -t db-<ts>.sql.gz
```

2. 恢复数据库（会删除并重建 public schema）：

```bash
docker compose -f deploy/docker-compose.yml exec -T postgres \
  psql -U shrike -d shrike -v ON_ERROR_STOP=1 \
  -c 'DROP SCHEMA public CASCADE; CREATE SCHEMA public;'

gunzip -c db-<ts>.sql.gz | \
  docker compose -f deploy/docker-compose.yml exec -T postgres \
  psql -U shrike -d shrike -v ON_ERROR_STOP=1
```

3. 恢复上传目录：

```bash
docker compose -f deploy/docker-compose.yml run --rm --no-deps \
  -T --entrypoint sh platform \
  -c 'rm -rf /data/uploads && tar -xzf - -C /data' < uploads-<ts>.tar.gz
```

4. 启动并自检：

```bash
docker compose -f deploy/docker-compose.yml up -d
docker compose -f deploy/docker-compose.yml exec platform /platform doctor
```

5. 验证：登录管理端，确认赛事、队伍、靶机、比分与备份前一致；打开最近一次导出核对分数。

## 定时备份

在宿主机 crontab 中：

```cron
30 3 * * * cd /srv/shrike && BACKUP_DIR=/srv/shrike/backups deploy/backup.sh >> /var/log/shrike-backup.log 2>&1
```
```

- [ ] **Step 3: 语法与 dry-run 验证**

```bash
bash -n deploy/backup.sh
tmp=$(mktemp -d)
( cd "$tmp" && BACKUP_DIR="$tmp/backups" /home/decimo/awd_platform/shrike/deploy/backup.sh --dry-run )
test ! -e "$tmp/backups" && echo "dry-run wrote nothing"
rm -rf "$tmp"
```

Expected: 语法通过；dry-run 输出包含 `pg_dump` 与 `tar`，且 `backups` 目录不存在。

- [ ] **Step 4: README 链接**

在 README 的部署/运维相关小节加入：

```markdown
备份与恢复：见 [docs/backup-restore.md](docs/backup-restore.md)。
```

- [ ] **Step 5: 提交**

```bash
git add deploy/backup.sh docs/backup-restore.md README.md
git commit -m "feat: add backup script and restore guide"
```

---

### Task 6: doctor 迁移版本与备份目录检查

**Files:**
- Modify: `internal/store/migrations.go`
- Modify: `internal/doctor/doctor.go`
- Test: `internal/doctor/doctor_test.go`
- Test: `internal/store/migrations_test.go`（若无则新建）

**Interfaces:**
- `store.MigrationsVersion() (uint, error)`：嵌入迁移文件的最大版本号。
- doctor 新增 `migrations`（数据库版本=嵌入版本且非 dirty）与 `backup directory`（设置 `BACKUP_DIR` 时可写）两项。

**约束：** 备份目录检查只在 `BACKUP_DIR` 非空时执行；未设置即跳过（备份属于宿主机侧职责，进程内未配置就没有可检查的目录）。检查只校验目标目录或其父目录可写，绝不创建目录本身；错误信息同时给出配置路径与探测目录。

- [ ] **Step 1: 写失败测试**

`internal/store/migrations_test.go`：

```go
package store

import "testing"

func TestMigrationsVersion(t *testing.T) {
	version, err := MigrationsVersion()
	if err != nil {
		t.Fatalf("MigrationsVersion: %v", err)
	}
	if version < 5 {
		t.Fatalf("version = %d, want >= 5", version)
	}
}
```

`internal/doctor/doctor_test.go` 追加：

```go
func TestMigrationState(t *testing.T) {
	if err := migrationState(5, 5, false); err != nil {
		t.Fatalf("equal: %v", err)
	}
	if err := migrationState(4, 5, false); err == nil {
		t.Fatalf("behind should fail")
	}
	if err := migrationState(5, 5, true); err == nil {
		t.Fatalf("dirty should fail")
	}
}

func TestBackupDirWritable(t *testing.T) {
	dir := t.TempDir()
	if err := checkBackupDir(""); err != nil {
		t.Fatalf("unset BACKUP_DIR should be skipped: %v", err)
	}
	if err := checkBackupDir(dir); err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	target := filepath.Join(dir, "backups")
	if err := checkBackupDir(target); err != nil {
		t.Fatalf("missing dir with writable parent: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("missing dir must not be created: %v", err)
	}
	if err := checkBackupDir(filepath.Join(dir, "missing", "nested")); err == nil {
		t.Fatalf("missing parent should fail")
	}
}

func TestBackupDirUnwritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	err := checkBackupDir(locked)
	if err == nil {
		t.Fatalf("read-only dir should fail")
	}
	if !strings.Contains(err.Error(), locked) || !strings.Contains(err.Error(), "不可写（探测") {
		t.Fatalf("error should name path and probe: %v", err)
	}
}
```

（`os`、`path/filepath`、`strings` import 加进 doctor_test.go。）

- [ ] **Step 2: 运行测试确认失败**

```bash
go test ./internal/store ./internal/doctor -run 'TestMigrationsVersion|TestMigrationState|TestBackupDir' -v
```

Expected: FAIL（`undefined: MigrationsVersion`、`migrationState`、`checkBackupDir`）。

- [ ] **Step 3: 实现版本读取**

`internal/store/migrations.go` 追加：

```go
// MigrationsVersion returns the highest N from migrations/NNNN_*.up.sql.
func MigrationsVersion() (uint, error) {
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return 0, err
	}
	var max uint
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".up.sql") {
			continue
		}
		prefix, _, ok := strings.Cut(name, "_")
		if !ok {
			continue
		}
		n, err := strconv.ParseUint(prefix, 10, 32)
		if err != nil {
			return 0, fmt.Errorf("迁移文件名不合法: %s", name)
		}
		if uint(n) > max {
			max = uint(n)
		}
	}
	if max == 0 {
		return 0, errors.New("没有找到迁移文件")
	}
	return max, nil
}
```

（imports 增加 `fmt`、`strconv`；`errors`/`strings` 已有。）

- [ ] **Step 4: doctor 检查**

`internal/doctor/doctor.go` 追加：

```go
func Checks(ctx context.Context, cfg config.Config) []Check {
	expected, versionErr := store.MigrationsVersion()
	migrationsErr := versionErr
	if migrationsErr == nil {
		migrationsErr = checkMigrations(ctx, cfg.DatabaseURL, expected)
	}
	return []Check{
		{Name: "config", Err: nil},
		{Name: "database", Err: checkDatabase(ctx, cfg.DatabaseURL)},
		{Name: "migrations", Err: migrationsErr},
		{Name: "checker directory", Err: checkDirectory(cfg.CheckerDir)},
		{Name: "port range", Err: validatePortRange(cfg.PortRangeStart, cfg.PortRangeEnd)},
		{Name: "docker", Err: checkDocker(ctx)},
		{Name: "port pool", Err: checkPortPool(ctx, cfg)},
		{Name: "disk space", Err: checkDisk(cfg.UploadDir)},
		{Name: "backup directory", Err: checkBackupDir(os.Getenv("BACKUP_DIR"))},
	}
}

func checkMigrations(ctx context.Context, databaseURL string, expected uint) error {
	pool, err := store.Open(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	var version int64
	var dirty bool
	if err := pool.QueryRow(ctx,
		`SELECT version, dirty FROM schema_migrations LIMIT 1`).Scan(&version, &dirty); err != nil {
		return fmt.Errorf("读取 schema_migrations 失败（是否已迁移？）: %w", err)
	}
	return migrationState(uint(version), expected, dirty)
}

func migrationState(version, expected uint, dirty bool) error {
	if dirty {
		return fmt.Errorf("数据库迁移处于 dirty 状态（version %d），需要人工修复", version)
	}
	if version < expected {
		return fmt.Errorf("数据库迁移落后：当前 %d，期望 %d", version, expected)
	}
	if version > expected {
		return fmt.Errorf("数据库版本 %d 高于程序内嵌的 %d，请升级程序", version, expected)
	}
	return nil
}

func checkBackupDir(dir string) error {
	if dir == "" {
		return nil
	}
	info, err := os.Stat(dir)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("备份目录 %s 不是目录", dir)
		}
		return probeWritable(dir, dir)
	}
	if !os.IsNotExist(err) {
		return fmt.Errorf("备份目录 %s 不可用: %w", dir, err)
	}
	parent := filepath.Dir(dir)
	if _, err := os.Stat(parent); err != nil {
		return fmt.Errorf("备份目录 %s 不存在且父目录不可用: %w", dir, err)
	}
	return probeWritable(dir, parent)
}

func probeWritable(target, dir string) error {
	f, err := os.CreateTemp(dir, ".doctor-backup-*")
	if err != nil {
		return fmt.Errorf("备份目录 %s 不可写（探测 %s）: %w", target, dir, err)
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}
```

（`path/filepath` import；若 `store.Open` 只返回 pool 已存在。`checkMigrations` 的 `schema_migrations` 表不存在时给出明确错误。`BACKUP_DIR` 未设置时检查直接通过，不探测 `./backups`；目标目录缺失时只探测父目录，不创建目录。）

- [ ] **Step 5: 运行测试与 doctor**

```bash
go build ./...
go test ./internal/store ./internal/doctor -v
go run ./cmd/server doctor 2>&1 | tail -20
```

Expected: 单测通过；doctor 在本地开发库上显示 `[ OK ] migrations`，未设置 `BACKUP_DIR` 时 `backup directory` 也显示 `[ OK ]`（跳过）；在备份宿主机上以 `BACKUP_DIR=<备份目录>` 运行时应显示 `[ OK ] backup directory`，目录不可写时失败信息同时给出配置路径与探测目录（若开发库未启动，docker/DB 项失败属预期）。

- [ ] **Step 6: 提交**

```bash
git add internal
git commit -m "feat: check migration version and backup directory in doctor"
```

---

### Task 7: 部署与容量文档

**Files:**
- Create: `docs/deploy.md`
- Modify: `README.md`（部署文档链接与 M5 状态）

**Interfaces:**
- 文档覆盖：环境变量、Compose 拓扑、TLS/域名、端口、Docker socket 风险、升级、健康检查、日志、容量估算、doctor、备份链接。

- [ ] **Step 1: 写文档**

`docs/deploy.md`：

```markdown
# 部署与容量

## 拓扑

`deploy/docker-compose.yml` 启动三个服务：

- `postgres`：PostgreSQL 16，数据在 `shrike-pg` volume。
- `platform`：Shrike 服务，挂载 `/var/run/docker.sock`、`./checkers`（只读）、`shrike-uploads`。
- `caddy`：TLS 终止与反向代理，数据在 `caddy-data`/`caddy-config`。

只暴露 Caddy 的 80/443；Postgres 与平台只通过内部网络访问。

## 环境变量

见 `deploy/docker-compose.yml`。最少需要：

| 变量 | 说明 |
|---|---|
| `PUBLIC_BASE_URL` | 外部访问地址，如 `https://ctf.example.com` |
| `PUBLIC_HOST` | 靶机对外主机名/IP（Checker 与选手访问端口用） |
| `SECRET_KEY` | 至少 32 字节随机值；弱密钥拒绝启动 |
| `POSTGRES_PASSWORD` | 数据库密码 |
| `ADMIN_BOOTSTRAP_TOKEN` | 首次 `/setup` 的一次性令牌 |
| `PORT_RANGE_START`/`END` | 靶机宿主端口池，默认 20000–30000 |
| `TZ` | 默认 `Asia/Shanghai` |

## 首次启动

```bash
cp .env.example .env   # 若存在；否则按上表创建
docker compose -f deploy/docker-compose.yml up -d
docker compose -f deploy/docker-compose.yml exec platform /platform doctor
```

打开 `https://<域名>/setup`，用 `ADMIN_BOOTSTRAP_TOKEN` 创建平台管理员；入口随后关闭。

## TLS 与域名

`deploy/Caddyfile` 使用 `PUBLIC_DOMAIN` 自动申请证书。DNS 需先把域名指向宿主机；80/443 必须可达。内网演练可用 `localhost` + HTTP（Caddy 配置会按域名处理）。

## Docker socket 风险

平台挂载 `/var/run/docker.sock`，等价于宿主机 root。要求：

- 专用主机，不与其他业务混部；
- 平台账号只给必要人员；
- 能访问平台管理端的人视为可接管宿主机；
- 后续可评估 rootless Docker/Podman。

## 端口

靶机端口从 `PORT_RANGE_START..PORT_RANGE_END` 事务性分配，需要防火墙放行该范围到宿主机。端口池不足时，doctor 会报告可用数量。

## 升级

```bash
cd /srv/shrike
git pull
docker compose -f deploy/docker-compose.yml build platform
docker compose -f deploy/docker-compose.yml up -d
docker compose -f deploy/docker-compose.yml exec platform /platform doctor
```

迁移在平台启动时执行；doctor 的 `migrations` 项会拒绝落后或 dirty 的数据库。

## 日志

平台输出结构化 JSON 到 stdout；`docker compose logs -f platform` 查看。关键任务带 `event_id`/`round_id`。

## 容量估算

参考（轻量镜像、单机）：

| 宿主机 | 队伍 × 靶机 | 说明 |
|---|---|---|
| 8 核 16GB | ~50 × 3 | 预留 20% 余量 |
| 16 核 32GB | ~100 × 3 | 接近单机上限，需压测确认 |

估算方法：每靶机按 `cpu_limit`/`memory_mb` 求和，加上平台与 Postgres 约 2 核/4GB；端口池至少 `队伍数 × 靶机数 + 20%`。超过单机容量时应拆分多主机（v2 范围）。

## 自检

`platform doctor` 检查：配置、数据库、迁移版本、Checker 目录、端口范围、Docker、端口池、磁盘、备份目录。部署后与每次升级后各跑一次。

## 备份

见 [backup-restore.md](backup-restore.md)。
```

- [ ] **Step 2: README 链接与状态**

在 README 顶部状态行与 M4 章节后加入：

```markdown
部署、容量与升级：见 [docs/deploy.md](docs/deploy.md)；备份恢复见 [docs/backup-restore.md](docs/backup-restore.md)。
```

并把 M5 状态写成“M5 运维就绪（审计/导出/备份/部署文档）已完成；反作弊、E2E 与压测归 Plan 5B”。

- [ ] **Step 3: 校验链接与命令**

```bash
grep -n "docs/deploy.md\|docs/backup-restore.md" README.md
bash -n deploy/backup.sh
go run ./cmd/server doctor 2>&1 | head -15
```

Expected: README 两处链接存在；脚本语法通过；doctor 至少打印各项名称。

- [ ] **Step 4: 提交**

```bash
git add docs/deploy.md README.md
git commit -m "docs: add deployment and capacity guide"
```

---

### Task 8: 验收与恢复演练

**Files:**
- Modify: `README.md`（验收记录与 M5 边界）
- Test: 全量回归（无新增源码）

**Interfaces:**
- Consumes: Task 1–7 的全部端点、脚本与文档。

- [ ] **Step 1: 恢复演练（开发库）**

用本地 Postgres 做一次“导出 → 建临时库 → 导入 → 校验”的演练：

```bash
export SRC='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable'
export ADMIN_DSN='postgres://shrike:shrike@localhost:55432/postgres?sslmode=disable'
psql "$ADMIN_DSN" -v ON_ERROR_STOP=1 -c 'DROP DATABASE IF EXISTS shrike_restore_test' \
  -c 'CREATE DATABASE shrike_restore_test'
pg_dump "$SRC" --no-owner --no-privileges | psql 'postgres://shrike:shrike@localhost:55432/shrike_restore_test?sslmode=disable' -v ON_ERROR_STOP=1
psql 'postgres://shrike:shrike@localhost:55432/shrike_restore_test?sslmode=disable' -v ON_ERROR_STOP=1 \
  -c 'SELECT count(*) FROM events' -c 'SELECT count(*) FROM users' -c 'SELECT version, dirty FROM schema_migrations'
psql "$ADMIN_DSN" -v ON_ERROR_STOP=1 -c 'DROP DATABASE shrike_restore_test'
```

Expected: 导入无错误；`events`/`users` 计数与源库一致；`schema_migrations` 的 `dirty` 为 `f`；临时库已删除。

开发库是空的（`events`/`users` 都是 0），所以“计数一致”只是 0 对 0。为验证真实数据，另在 scratch 库 `shrike_drill_src` 里插入种子（users/events/teams/team_members/audit_logs），再 `pg_dump` 导入 `shrike_restore_test_data` 做逐表计数与序列校验（见下方验收记录）。宿主机 `pg_dump` 版本高于数据库时，dump 里的 `SET transaction_timeout = 0;` 需要过滤；`deploy/backup.sh` 在 `postgres:16-alpine` 容器内执行，不受影响。

- [ ] **Step 2: 全量验证**

```bash
go build ./...
go vet ./...
golangci-lint run
gofmt -l internal cmd
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' \
  go test -p 1 -race ./...
pnpm -C web test
pnpm -C web build
pnpm -C web lint
bash -n deploy/backup.sh
```

Expected: 全部通过；`gofmt -l` 为空；lint 只允许既有 warning。

- [ ] **Step 3: README 验收记录**

在 README 的 M5 章节加入：

```markdown
### M5 验收记录（Plan 5A）

- 审计：`GET /api/admin/audit`（按赛事/动作/游标）；赛事详情「审计」页签。
- 导出：`/api/admin/events/:id/export/{scores,submissions,audit}.csv`，UTF-8 BOM，导出动作写审计。
- 备份：`deploy/backup.sh`（`--dry-run` 可预演），恢复流程见 `docs/backup-restore.md`；开发库为空，另在 scratch 库做了带数据演练：users/events/teams/audit_logs 计数一致，schema_migrations 为 5 且 dirty=f。
- 自检：`platform doctor` 增加迁移版本与备份目录检查。
- 边界：反作弊告警、Playwright E2E、k6 压测与演练赛验收在 Plan 5B / M6。
```

- [ ] **Step 4: 验收对照**

- [ ] 审计范围与分页：`TestEventAuditScopedToEvent`、`TestGlobalAuditRequiresPlatformAdmin`、`AuditPanel` 测试。
- [ ] 导出不漏 Flag：`TestExportScoresCSV`、`TestExportSubmissionsAndAuditDoNotLeakFlags`、`ExportButtons` 测试。
- [ ] 备份脚本：`bash -n`、`--dry-run` 不落盘；恢复演练计数一致。
- [ ] doctor：`TestMigrationsVersion`、`TestMigrationState`、`TestBackupDirWritable`、`TestBackupDirUnwritable`。
- [ ] 文档链接：README 指向 `docs/deploy.md` 与 `docs/backup-restore.md`。

- [ ] **Step 5: 提交**

```bash
git add README.md
git commit -m "docs: record M5 ops acceptance"
```

---

## 完成定义

- 审计可按赛事查看、按动作过滤、游标翻页；全局审计仅平台管理员。
- 成绩、有效提交、审计可导出 CSV（BOM、无 Flag），导出动作有审计。
- `deploy/backup.sh` 可预演、可执行、有校验和与保留策略；恢复文档可照做，开发库演练通过。
- `platform doctor` 能发现迁移落后/dirty 与备份目录不可写。
- 部署、容量、升级、风险与备份文档齐全，README 链接可达。
- 全量 Go/前端测试与 lint 通过；Plan 5B 的反作弊、E2E、压测与 M6 演练明确列为后续。
