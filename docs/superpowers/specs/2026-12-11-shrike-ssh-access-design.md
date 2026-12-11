# Shrike 每队 SSH 访问设计

日期：2026-12-11
状态：已确认设计，待实现

## 背景

平台目前只把靶机的一个 `internal_port` 发布到宿主机端口池，选手端只显示端口，没有 SSH 用户名/密码，也没有第二个发布端口。AWD 队伍需要登录自己的靶机进行防守和修补，因此需要：

- 每个 gamebox 独立的 SSH 凭据；
- 服务端口与 SSH 端口同时可达；
- 凭据只对本队可见，重置后轮换；
- 镜像有明确的接入约定。

## 目标

1. 靶机可启用 SSH，配置 SSH 用户与容器内端口（默认 root / 22）。
2. 每个 gamebox 生成独立随机密码，加密存库，通过环境变量注入容器。
3. 平台为每个 gamebox 额外分配一个宿主机 SSH 端口，与服务端口同时发布。
4. 本队成员在 `/play` 看到本队 SSH 命令/用户名/密码；赛事管理员在运维台可见并可重置；裁判不可见。
5. 每次重置/重建轮换密码，旧密码失效。

## 非目标

- 不实现网页终端、SSH 跳板、会话录屏或登录审计。
- 不支持第三个发布端口。
- 不改变现有 checker：SSH 端口不参与判活。
- 不支持无 sshd 的镜像自动获得 SSH。

## 数据模型

新增迁移 `000009_ssh_access`：

```sql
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

- 现有 `port_allocations` 行回填为 `kind='service'`（默认值即可）。
- `schema.sql` 同步更新。
- 未启用 SSH 的靶机：`ssh_port` 为 NULL，gamebox 不分配 SSH 端口、不注入 SSH 环境变量。

## 凭据

### 生成与存储

- 每个 gamebox 在创建/重置时生成 24 字符密码：18 字节 `crypto/rand`，`base64.RawURLEncoding`。
- 使用独立密钥加密：`HKDF-SHA256(SECRET_KEY, info="shrike ssh credential v1")` → AES-256-GCM；密文存 `gameboxes.ssh_password_ciphertext`。
- 与 Flag 加密密钥分离，避免同一密钥跨用途。
- 密码明文只在创建请求的生命周期内存在：生成 → 注入 env → 容器创建成功 → 存密文。创建失败不写库。
- 日志与审计不记录明文；审计只记 `gamebox.ssh.rotated` 与 gamebox id。

### 注入约定

创建容器时在目标 `env` 基础上追加：

```text
SSH_USER=<targets.ssh_user>
SSH_PASSWORD=<随机密码>
SSH_PORT=<targets.ssh_port>
```

镜像入口脚本必须：

1. 确保 `SSH_USER` 用户存在；
2. 用 `SSH_PASSWORD` 设置其密码；
3. 启动 sshd 并监听 `SSH_PORT`；
4. 允许该用户登录（如 root 登录需显式开启）。

不满足约定的镜像不会提供可用的 SSH，平台不做兜底 exec。

## 端口与运行时

- `targets.ssh_enabled=true` 时，每个 gamebox 分配两个宿主端口：
  - 服务端口：现有 `internal_port`；
  - SSH 端口：`ssh_port`。
- `port_allocations` 用 `kind` 区分；分配/释放按 `(gamebox_id, kind)` 操作。
- `gamebox.Spec` 增加：
  - `SSHInternalPort int32`（0 表示不启用）
  - `SSHHostPort int32`
- `gamebox.Handle` 增加 `SSHHostPort int32`。
- Docker 运行时在 `ExposedPorts` / `PortBindings` 中同时加入两个端口；Inspect/Reset 同时读取两个宿主端口。
- Fake 运行时保存并返回 SSH 端口，供测试使用。
- 端口冲突：释放该 gamebox 的两类端口，重新分配后重试一次；仍失败则 gamebox 进入 error。
- `ResetResult` 增加 `SSHHostPort` 与 `SSHPortChanged`。
- `buildSpec` 负责注入 SSH env；只有 `ssh_enabled` 时注入。

## API

### 靶机

`GET/POST/PATCH /api/admin/events/{id}/targets` 增加：

```json
{
  "ssh_enabled": false,
  "ssh_port": 22,
  "ssh_user": "root"
}
```

- `ssh_enabled=false` 时忽略/清空 `ssh_port`。
- `ssh_enabled=true` 且未提供 `ssh_port` 时默认 22；提供时必须 1–65535。
- `ssh_port` 不得等于 `internal_port`；`ssh_user` 必须非空、≤32 字符、不含空白与冒号。
- 表单与接口使用相同校验。

### 选手

`GET /api/me/gameboxes` 的每个 item 增加可选对象：

```json
{
  "ssh": {
    "host": "192.168.239.92",
    "port": 20345,
    "username": "root",
    "password": "随机密码"
  }
}
```

- 仅返回本队自己的 gamebox。
- `host` 取 `PUBLIC_HOST`；必须非空（生产配置已设置）。
- 未启用 SSH 或容器未 running 时不返回 `ssh`。

### 管理端

- `GET /api/admin/events/{id}/gameboxes` 的每个 item 增加同样的 `ssh` 对象。
- 仅平台管理员与赛事 admin 可见密码；referee 响应中不包含密码（可返回 `ssh` 的 host/port/user，但不含 password；实现时统一不返回 `ssh` 给 referee）。
- 重置接口响应包含新的 SSH 端口与是否变化。

## 前端

### 靶机表单

在「题目·靶机」表单增加：

- `启用 SSH` 开关；
- `SSH 用户`（默认 root）；
- `容器内 SSH 端口`（默认 22）；
- 提示文案：镜像必须读取 `SSH_USER/SSH_PASSWORD/SSH_PORT` 并启动 sshd。

### 选手端

`/play` 靶机卡片增加 SSH 区块：

```text
SSH  root@192.168.239.92 -p 20345
密码  xxxxxxxxxxxxxxxxxxxxxxxx
```

- 仅本队成员可见；提供复制按钮。
- 容器未运行或未启用 SSH 时显示「等待分配」/不显示。

### 运维台

实例矩阵增加 SSH 列：`host:port`、用户名、密码（管理员可见，可复制）；重置后刷新新密码与端口。裁判视图不显示密码。

## 安全

- 密码密文存库；只有本队成员与赛事 admin 的响应解密。
- 不写日志、不进审计详情；`audit` 只记录轮换事件。
- 解密失败时省略 `ssh` 字段并记录 warn，不返回半截凭据。
- 重置/重建轮换密码；旧容器删除后旧密码无法使用。
- 当前部署是内网 HTTP，密码在浏览器与网络中是明文；正式对外应启用 HTTPS。
- SSH 端口公开在宿主机端口池，网络可达即可尝试登录；平台不做来源限制。

## 兼容与迁移

- 现有靶机默认 `ssh_enabled=false`，行为不变。
- 现有 gamebox 迁移后没有 SSH 端口/密码；给靶机启用 SSH 后，已有 gamebox 仍保持原状，必须由管理员重置（或删除后重新 provision）才会分配 SSH 端口与密码。
- 旧客户端忽略新增 JSON 字段。
- 不改变 checker、Flag、计分逻辑。

## 测试

1. 迁移：targets/gameboxes 新列、port_allocations kind、唯一索引；未启用 SSH 的旧数据保持可用。
2. 校验：ssh_port 必须 1–65535、不能等于 internal_port、未启用时必须为空。
3. 分配：启用 SSH 的 gamebox 拿到两个不同端口；释放后两端口都回到池中；冲突重试。
4. 运行时：Fake 与 Docker 双端口映射；Inspect/Reset 返回 SSH 端口；未启用时不发第二端口。
5. 凭据：创建/重置生成新密码；旧密码密文被覆盖；创建失败不写库；日志不含明文。
6. API：本人/本队可见；别队 404/不含；referee 无密码；admin 可见；未 running 不返回。
7. 前端：靶机表单字段与校验、选手 SSH 卡片、运维台 SSH 列；全量 web 测试与构建。
8. 部署后实测：启用 SSH 的测试靶机，`ssh -p` 可登录；重置后旧密码失败、新密码成功；停用/未启用靶机无 SSH 区块。

## 风险

- **镜像不遵守约定**：SSH 连接失败，但服务 checker 仍正常；文档与表单提示必须明确。
- **端口翻倍**：每个启用 SSH 的靶机占用两个端口，`PORT_RANGE` 需足够（10 队 × 2 靶机 = 40 个端口，现有 20000–30000 足够）。
- **密码泄露**：内网 HTTP 下浏览器/网络可见明文；重置可轮换。正式环境应上 HTTPS。
- **SSH 端口不参与 checker**：sshd 挂了不会被平台判负，选手需自行发现；后续可加 TCP 检查。
- **重置换端口**：SSH 端口可能变化，选手需重新查看；前端与运维台必须刷新。
