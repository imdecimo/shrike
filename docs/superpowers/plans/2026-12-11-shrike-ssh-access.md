# 每队 SSH 访问 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 每个启用 SSH 的靶机为每个 gamebox 生成独立密码，同时发布服务端口与 SSH 端口，本队选手可在 `/play` 看到连接信息，管理员在运维台可见并可重置轮换。

**Architecture:** `targets` 增加 SSH 配置，`gameboxes` 保存 SSH 宿主端口与密码密文，`port_allocations` 用 `kind` 区分两类端口；凭据由独立 HKDF+AES-GCM 密钥加密，创建/重置时生成并通过 `SSH_USER/SSH_PASSWORD/SSH_PORT` 注入；Docker/Fake 运行时同时发布两个端口；选手与管理端 API 按权限解密展示。

**Tech Stack:** Go（pgx/sqlc、Docker SDK、crypto/rand、HKDF、AES-GCM）、React + TanStack Query、Vitest。

**Spec:** `docs/superpowers/specs/2026-12-11-shrike-ssh-access-design.md`

## Global Constraints

- 只有 `ssh_enabled=true` 的靶机分配 SSH 端口与密码；未启用时行为与现在完全一致。
- `ssh_port` 必须 1–65535 且不能等于 `internal_port`；`ssh_user` 非空、≤32 字符、不含空白与冒号；启用且未给端口时默认 22。
- 每个 gamebox 两个宿主端口：服务端口 + SSH 端口；端口池 `kind` 为 `service` / `ssh`。
- 密码 24 字符（18 字节 `crypto/rand` + `base64.RawURLEncoding`），用 `SECRET_KEY` 经 HKDF（info `shrike ssh credential v1`）派生的 AES-256-GCM 加密存 `gameboxes.ssh_password_ciphertext`。
- 每次创建/重置生成新密码；容器创建成功后才写库；日志/审计/实时 gameboxes 广播不得出现明文密码。
- 本队成员与赛事 platform_admin/admin 可见密码；referee 不可见。
- 不新增第三方依赖；不改 checker 判活逻辑。
- `pnpm -C web test/build/lint`、`go build/vet/gofmt`、相关 Go 测试必须通过。

## Review Focus

1. **密码泄露面**：实时 `gameboxes` 广播、审计、日志、referee 响应、非本队选手响应都不得出现密码。
2. **失败不落库**：容器创建失败时不能写入新密码/端口；旧容器已删除时 gamebox 进入 error 而不是假 running。
3. **端口一致性**：两个端口都必须写入 `port_allocations`，释放/重分配不能只处理一个；Docker inspect 与 DB 端口一致。
4. **迁移兼容**：旧 target 默认关闭 SSH，旧 gamebox 没有 SSH 端口；现有服务和 checker 不受影响。
5. **镜像约定**：未读取 `SSH_USER/SSH_PASSWORD/SSH_PORT` 的镜像不应被平台误判为成功；文档/表单提示必须明确。

---

### Task 1: 迁移、靶机 SSH 配置与表单

**Files:**
- Create: `internal/store/migrations/000009_ssh_access.up.sql`
- Create: `internal/store/migrations/000009_ssh_access.down.sql`
- Modify: `internal/store/schema.sql`
- Modify: `internal/store/queries/targets.sql`
- Modify: `internal/target/target.go`（Input/FromDB/Validate）
- Test: `internal/target/target_test.go`
- Modify: `internal/httpapi/targets.go`（request/response/params）
- Test: `internal/httpapi/targets_test.go`
- Modify: `web/src/lib/types.ts`（Target 字段）
- Modify: `web/src/pages/admin/TargetForm.tsx`
- Test: `web/src/pages/admin/TargetForm.test.tsx`

**Interfaces:**
- `target.Input` 增加 `SSHEnabled bool`、`SSHPort int`、`SSHUser string`。
- `targetResponse` 增加 `ssh_enabled`、`ssh_port`、`ssh_user`。
- 迁移 9 同时增加 `targets`、`gameboxes`、`port_allocations` 列（见 Global Constraints）。

- [ ] **Step 1: 写迁移与 schema**

```sql
-- 000009_ssh_access.up.sql
ALTER TABLE targets
  ADD COLUMN ssh_enabled BOOLEAN NOT NULL DEFAULT FALSE,
  ADD COLUMN ssh_port INTEGER,
  ADD COLUMN ssh_user TEXT NOT NULL DEFAULT 'root',
  ADD CONSTRAINT targets_ssh_port_check CHECK (
    (ssh_enabled = FALSE AND ssh_port IS NULL)
    OR (ssh_enabled = TRUE AND ssh_port BETWEEN 1 AND 65535 AND ssh_port <> internal_port)
  );

ALTER TABLE gameboxes
  ADD COLUMN ssh_host_port INTEGER CHECK (ssh_host_port BETWEEN 1 AND 65535),
  ADD COLUMN ssh_password_ciphertext BYTEA;

ALTER TABLE port_allocations
  ADD COLUMN kind TEXT NOT NULL DEFAULT 'service'
    CHECK (kind IN ('service','ssh'));

CREATE UNIQUE INDEX port_allocations_gamebox_kind_key
  ON port_allocations (gamebox_id, kind) WHERE gamebox_id IS NOT NULL;
```

```sql
-- 000009_ssh_access.down.sql
DROP INDEX IF EXISTS port_allocations_gamebox_kind_key;
ALTER TABLE port_allocations DROP COLUMN kind;
ALTER TABLE gameboxes DROP COLUMN ssh_password_ciphertext, DROP COLUMN ssh_host_port;
ALTER TABLE targets DROP CONSTRAINT targets_ssh_port_check;
ALTER TABLE targets DROP COLUMN ssh_user, DROP COLUMN ssh_port, DROP COLUMN ssh_enabled;
```

同步 `internal/store/schema.sql` 的三张表定义。

- [ ] **Step 2: 写 target 校验失败测试**

```go
func TestValidateSSH(t *testing.T) {
	base := validInput()
	base.SSHEnabled = true
	base.SSHPort = 0
	if errs := Validate(base, t.TempDir()); len(errs) != 0 {
		t.Fatalf("enabled without port should default to 22: %+v", errs)
	}
	base.SSHPort = base.InternalPort
	if errs := Validate(base, t.TempDir()); !hasField(errs, "ssh_port") {
		t.Fatalf("ssh port equal internal port must fail")
	}
	base.SSHPort = 22
	base.SSHUser = "bad user"
	if errs := Validate(base, t.TempDir()); !hasField(errs, "ssh_user") {
		t.Fatalf("invalid ssh user must fail")
	}
	base.SSHUser = "root"
	base.SSHEnabled = false
	base.SSHPort = 22
	if errs := Validate(base, t.TempDir()); len(errs) != 0 {
		t.Fatalf("disabled ssh should ignore port: %+v", errs)
	}
}
```

- [ ] **Step 3: 实现校验与默认值**

```go
if in.SSHEnabled {
	if in.SSHPort == 0 {
		in.SSHPort = 22
	}
	if in.SSHPort < 1 || in.SSHPort > 65535 {
		add("ssh_port", "SSH 端口需在 1–65535 之间")
	} else if in.SSHPort == in.InternalPort {
		add("ssh_port", "SSH 端口不能与服务端口相同")
	}
	if strings.TrimSpace(in.SSHUser) == "" || utf8.RuneCountInString(in.SSHUser) > 32 ||
		strings.ContainsAny(in.SSHUser, " \t\r\n:") {
		add("ssh_user", "SSH 用户需为 1–32 个非空白、非冒号字符")
	}
} else {
	in.SSHPort = 0
	if in.SSHUser == "" {
		in.SSHUser = "root"
	}
}
```

`FromDB` 映射 `t.SshEnabled`/`t.SshPort`/`t.SshUser`；`targetParams` 写入同样字段（`pgtype.Int4`）。

- [ ] **Step 4: 更新 httpapi request/response**

`createTargetRequest` 增加：

```go
SSHEnabled *bool   `json:"ssh_enabled"`
SSHPort    *int    `json:"ssh_port"`
SSHUser    string  `json:"ssh_user"`
```

`input()` 设置默认 `SSHUser: "root"`，`SSHEnabled`/`SSHPort` 按指针覆盖。`targetResponse`/`toTargetResponse` 输出三字段。PATCH 请求同样支持三字段（未提供保持原值）。

- [ ] **Step 5: 前端表单**

`Target` 类型加：

```ts
ssh_enabled: boolean
ssh_port: number | null
ssh_user: string
```

`TargetForm` schema 增加 `ssh_enabled: z.boolean()`、`ssh_port: z.number().int().min(1).max(65535).nullable()`、`ssh_user: z.string().min(1).max(32)`；提交时启用且端口为空则填 22；表单增加开关（`<input type="checkbox">` 或现有 Switch 组件）、SSH 用户、SSH 端口三个字段，并显示提示：

> 镜像必须读取 `SSH_USER` / `SSH_PASSWORD` / `SSH_PORT` 并启动 sshd，否则 SSH 不可用。

- [ ] **Step 6: 测试与提交**

Run: `go test ./internal/target ./internal/httpapi -run 'Target|SSH' -count=1`
Run: `pnpm -C web test -- TargetForm`
Expected: PASS。
Commit: `feat: add SSH target configuration`

---

### Task 2: 凭据包与 gamebox 密码生命周期

**Files:**
- Create: `internal/credential/keyring.go`
- Test: `internal/credential/keyring_test.go`
- Modify: `internal/config/config.go`（`SecretKey` 已有则跳过）
- Modify: `cmd/server/main.go`（构造 keyring，传给 gamebox 服务与 handlers）
- Modify: `internal/gamebox/service.go`（Config、buildSpec、provision/reset）
- Modify: `internal/gamebox/orchestrator.go`（Spec/Handle SSH 字段，先加字段）
- Modify: `internal/store/queries/gameboxes.sql`（`SetGameboxRunning` 增加 ssh 字段）
- Test: `internal/gamebox/service_test.go` / `fake_test.go`

**Interfaces:**
- `credential.NewKeyring(secret []byte) (*Keyring, error)`
- `Keyring.Encrypt(plain string) ([]byte, error)` / `Decrypt([]byte) (string, error)`
- `credential.GeneratePassword() (string, error)`
- `gamebox.Config.Credentials *credential.Keyring`
- `buildSpec(..., sshPort int32, sshPassword string)`；`Spec.SSHInternalPort/SSHHostPort`。

- [ ] **Step 1: 写 keyring 测试**

```go
func TestKeyringRoundTrip(t *testing.T) {
	k, err := NewKeyring([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil { t.Fatal(err) }
	pw, err := GeneratePassword()
	if err != nil { t.Fatal(err) }
	if len(pw) != 24 { t.Fatalf("password len = %d", len(pw)) }
	ct, err := k.Encrypt(pw); if err != nil { t.Fatal(err) }
	got, err := k.Decrypt(ct); if err != nil { t.Fatal(err) }
	if got != pw { t.Fatalf("got %q", got) }
	ct[0] ^= 1
	if _, err := k.Decrypt(ct); err == nil { t.Fatal("tampered ciphertext must fail") }
}
```

- [ ] **Step 2: 实现 keyring**

```go
const keyInfo = "shrike ssh credential v1"

func NewKeyring(secret []byte) (*Keyring, error) {
	if len(secret) < 32 { return nil, errors.New("SECRET_KEY 至少需要 32 字节") }
	r := hkdf.New(sha256.New, secret, nil, []byte(keyInfo))
	key := make([]byte, 32)
	if _, err := io.ReadFull(r, key); err != nil { return nil, err }
	return &Keyring{key: key}, nil
}

func GeneratePassword() (string, error) {
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil { return "", err }
	return base64.RawURLEncoding.EncodeToString(raw), nil
}
```

`Encrypt`/`Decrypt` 用 AES-256-GCM，nonce 前置；`Decrypt` 校验长度。

- [ ] **Step 3: 接入 gamebox 服务**

`cmd/server/main.go`：

```go
credKeyring, err := credential.NewKeyring(cfg.SecretKey)
if err != nil { log.Fatal(err) }
gameSvc := gamebox.New(gamebox.Config{ /* existing */ Credentials: credKeyring })
```

`gamebox.Config` 增加 `Credentials *credential.Keyring`。

- [ ] **Step 4: 生成/注入/存储**

`buildSpec` 改为接收 `sshPort int32, sshPassword string`：

```go
if tg.SshEnabled {
	spec.SSHInternalPort = int32(tg.SshPort.Int32)
	if sshPassword != "" {
		spec.Env["SSH_USER"] = tg.SshUser
		spec.Env["SSH_PASSWORD"] = sshPassword
		spec.Env["SSH_PORT"] = strconv.Itoa(int(tg.SshPort.Int32))
	}
}
```

在 provision/reset 创建容器前：

```go
sshPassword := ""
var sshCipher []byte
if tg.SshEnabled {
	sshPassword, err = credential.GeneratePassword()
	if err != nil { ... }
	sshCipher, err = s.credentials.Encrypt(sshPassword)
	if err != nil { ... }
}
spec, err := buildSpec(claimed, tg, network, port, 0 /* sshHostPort Task 3 */, sshPassword)
```

容器创建成功后 `SetGameboxRunning` 增加参数：

```go
SSHHostPort: pgtype.Int4{},
SSHPasswordCiphertext: sshCipher,
```

（Task 3 再填真实 SSH 宿主端口。）

- [ ] **Step 5: 测试**

Fake runtime 捕获最后一次 `Spec`，断言启用 SSH 时 `Env["SSH_PASSWORD"]` 非空、`SSH_USER/SSH_PORT` 正确；查询 gamebox 行断言密文可解密为 env 中的密码；未启用时无这些 env。重置两次断言密码不同。

Run: `go test ./internal/credential ./internal/gamebox -run 'SSH|Credential|Reset' -count=1`

- [ ] **Step 6: 提交**

Commit: `feat: generate per-gamebox SSH credentials`

---

### Task 3: 双端口分配、运行时与 API 暴露

**Files:**
- Modify: `internal/store/queries/port_allocations.sql`
- Modify: `internal/store/queries/gameboxes.sql`（`SetGameboxRunning`、列表查询增加 ssh 列）
- Modify: `internal/store/queries/targets.sql` / generated
- Modify: `internal/gamebox/portpool.go`
- Modify: `internal/gamebox/orchestrator.go`（Spec/Handle）
- Modify: `internal/gamebox/docker.go`、`fake.go`
- Modify: `internal/gamebox/service.go`（ensurePorts、ResetResult、SSHCredential）
- Modify: `internal/httpapi/gameboxes.go`、`player.go`
- Tests: `internal/gamebox/*_test.go`、`internal/httpapi/*_test.go`
- Modify: `web/src/lib/types.ts`

**Interfaces:**
- `PortPool.Allocate(ctx, tx, eventID, gameboxID int64, kind string) (int32, error)`
- `Handle.SSHHostPort int32`；`Spec.SSHInternalPort/SSHHostPort`
- `ResetResult.SSHHostPort int32`、`SSHPortChanged bool`
- `gamebox.SSHCredential{Username, Password, Host string, Port int32}`
- API `ssh` 对象：`{host,port,username,password}`。

- [ ] **Step 1: 改端口查询与 PortPool**

`port_allocations.sql`：

```sql
-- name: AllocatePort :one
INSERT INTO port_allocations (port, event_id, gamebox_id, kind)
SELECT p, sqlc.arg(event_id), sqlc.arg(gamebox_id), sqlc.arg(kind)
FROM generate_series(sqlc.arg(start_port)::int, sqlc.arg(end_port)::int) AS p
WHERE NOT EXISTS (SELECT 1 FROM port_allocations pa WHERE pa.port = p)
ORDER BY p LIMIT 1
ON CONFLICT (port) DO NOTHING
RETURNING port;
```

`PortPool.Allocate` 增加 `kind` 参数并传入。`AllocatePortParams` 增加 `Kind string`。

- [ ] **Step 2: 写端口/运行时失败测试**

Fake runtime 测试：

```go
func TestFakePublishesSSHPort(t *testing.T) {
	f := NewFake()
	h, err := f.Create(ctx, Spec{InternalPort: 80, SSHInternalPort: 22, HostPort: 20001, SSHHostPort: 20301, NetworkName: "awd-evt-1"})
	if err != nil { t.Fatal(err) }
	if h.HostPort != 20001 || h.SSHHostPort != 20301 { t.Fatalf("handle = %+v", h) }
	st, _ := f.Inspect(ctx, h)
	if st.SSHHostPort != 20301 { t.Fatalf("state = %+v", st) }
}
```

- [ ] **Step 3: 实现双端口**

Docker `Create`：

```go
ports := nat.PortMap{
	nat.Port(fmt.Sprintf("%d/tcp", spec.InternalPort)): {{HostIP: "0.0.0.0", HostPort: strconv.Itoa(int(spec.HostPort))}},
}
exposed := nat.PortSet{nat.Port(fmt.Sprintf("%d/tcp", spec.InternalPort)): struct{}{}}
if spec.SSHInternalPort > 0 {
	ssh := nat.Port(fmt.Sprintf("%d/tcp", spec.SSHInternalPort))
	ports[ssh] = []nat.PortBinding{{HostIP: "0.0.0.0", HostPort: strconv.Itoa(int(spec.SSHHostPort))}}
	exposed[ssh] = struct{}{}
}
```

Inspect 同时读取两个端口；`Handle.SSHHostPort`。Fake 保存 `SSHHostPort`。

- [ ] **Step 4: ensurePorts 与 reset**

把 `ensurePort` 改为返回两类端口：

```go
func (s *Service) ensurePorts(ctx context.Context, gb db.Gamebox, tg db.Target) (servicePort, sshPort int32, err error) {
	servicePort, _, err = s.ensurePortKind(ctx, gb, "service")
	if err != nil { return 0, 0, err }
	if tg.SshEnabled {
		sshPort, _, err = s.ensurePortKind(ctx, gb, "ssh")
	}
	return
}
```

`ensurePortKind` 复用现有逻辑，按 `kind` 查询/分配；`allocatePort` 增加 kind，并在 `DELETE FROM port_allocations WHERE gamebox_id=$1 AND kind<>$2` 只清理同类。

`SetGameboxRunning` 参数增加 `ssh_host_port`、`ssh_password_ciphertext`；provision/reset 成功后写入。

`ResetResult` 填 `SSHHostPort`/`SSHPortChanged`；重置前旧 SSH 端口与新端口比较。

- [ ] **Step 5: API 暴露**

`myGameboxes`：

```go
type mySSH struct {
	Host string `json:"host"`
	Port int32 `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}
type myGamebox struct { ... SSH *mySSH `json:"ssh,omitempty"` }
```

查询 `ListGameboxesWithFlagByTeam` 增加 `ssh_host_port`、`ssh_password_ciphertext`、`t.ssh_user`、`t.ssh_enabled`。仅 `status='running'` 且 `ssh_host_port` 有效时，解密后填充；`Host` 用 `h.cfg.PublicHost`。

`gamebox.Service.SSHCredential(ctx, gameboxID)` 供管理端使用：查询 gamebox+target，校验启用/running，解密并返回。管理端 `listGameboxes` 在调用者 role 为 platform_admin/admin 时附加 `ssh`；referee 不附加。实时 `publishGameboxes` 仍用不含密码的 `GameboxView`，不要改它。

- [ ] **Step 6: 前端类型**

`MyGamebox` / `GameboxView` 增加：

```ts
ssh?: { host: string; port: number; username: string; password: string }
```

- [ ] **Step 7: 测试与提交**

Run: `go test ./internal/gamebox ./internal/httpapi -run 'Port|SSH|Gamebox' -count=1`
Expected: PASS。
Commit: `feat: publish SSH port and credentials`

---

### Task 4: 选手端 SSH 卡片与运维台 SSH 列

**Files:**
- Modify: `web/src/pages/play/PlayPage.tsx`
- Test: `web/src/pages/play/PlayPage.test.tsx`
- Modify: `web/src/pages/admin/EventOpsPage.tsx`
- Modify: `web/src/pages/admin/InstanceMatrix.tsx`
- Test: `web/src/pages/admin/InstanceMatrix.test.tsx`
- Modify: `web/src/lib/types.ts`（若 Task 3 未完成）

**Interfaces:**
- Consumes: `MyGamebox.ssh`、`GameboxView.ssh`。

- [ ] **Step 1: 选手卡片**

在靶机卡片 `box.host_port` 说明下方增加：

```tsx
{box.ssh ? (
  <div className="mt-2 space-y-1 rounded bg-white/5 px-2 py-2 font-mono text-xs text-slate-300">
    <p>SSH {box.ssh.username}@{box.ssh.host} -p {box.ssh.port}</p>
    <p>密码 {box.ssh.password}</p>
  </div>
) : null}
```

测试 fixture 加 `ssh`，断言命令行与密码可见；无 `ssh` 时不渲染。

- [ ] **Step 2: 运维台 SSH 列**

`InstanceMatrix` 行增加一列：有 `ssh` 显示 `user@host:port` 与密码（管理员），无则 `—`。`EventOpsPage` 负责把 `GameboxView` 传入；重置后现有 `refreshInstances` 已会刷新列表，密码随之更新。

- [ ] **Step 3: 测试与提交**

Run: `pnpm -C web exec vitest run src/pages/play/PlayPage.test.tsx src/pages/admin/InstanceMatrix.test.tsx`
Run: `pnpm -C web test && pnpm -C web build`
Expected: PASS。
Commit: `feat: show SSH access on player and ops pages`

---

### Task 5: 全量验证、部署与 SSH 实测

**Files:** 无仓库改动；部署产物在远端。

- [ ] **Step 1: 全量验证**

```bash
go build ./...
go vet ./...
gofmt -l internal cmd
TEST_DATABASE_URL='postgres://shrike:shrike@localhost:55432/shrike?sslmode=disable' go test -p 1 ./...
pnpm -C web test
pnpm -C web build
pnpm -C web lint
```

- [ ] **Step 2: 构建部署**

按 `docs/agent-operator-guide.md` 第 3 节构建 `shrike-platform:latest`，`docker save | ssh docker load`，再 `up -d --no-build --force-recreate platform`。

- [ ] **Step 3: 远程实测**

1. 在管理端给一个测试靶机启用 SSH（镜像需支持 `SSH_USER/SSH_PASSWORD/SSH_PORT`），重置该 gamebox。
2. 选手端 `/play` 显示 SSH 命令与密码；用实际 `ssh -p <port> <user>@192.168.239.92` 登录成功。
3. 重置后旧密码失败、新密码成功，端口变化时页面刷新。
4. 用未启用 SSH 的靶机确认无 SSH 区块；referee 账号访问运维台不显示密码。
5. 检查 `docker compose logs platform` 没有明文密码。

- [ ] **Step 4: 报告**

列出迁移版本、靶机字段、端口分配、凭据轮换、测试结果、部署 URL 与 SSH 实测结果；未实测项明确说明。
