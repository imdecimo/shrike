# Shrike 选手头像与上传基础设施设计

日期：2026-12-06
状态：已确认设计，待实现

## 背景

平台目前没有头像/图标配置：`users` 没有头像字段，`teams.logo_path` 只有列没有上传与展示，前端没有图片上传入口，`UPLOAD_DIR` 仅用于 doctor 磁盘检查。用户希望先补选手头像，并建立一套后续可复用的图片上传、校验、存储与展示能力。

## 目标

1. 登录用户可以在账号设置上传/移除自己的头像。
2. 头像展示在顶部用户区、账号设置页、我的队伍成员列表、管理端用户列表。
3. 建立通用上传基础设施：multipart 接收、类型/尺寸校验、重编码去元数据、随机文件名、静态访问、旧文件清理。
4. 不改变现有登录、队伍、用户管理接口的语义，只增加 `avatar_url` 字段。

## 非目标

- 平台图标、赛事图标、队标配置放到下一轮，复用本轮的存储与上传能力。
- 不做头像裁剪 UI、外链头像、WebP（需要新增解码依赖）、榜单/大屏头像。
- 不引入对象存储；沿用 `UPLOAD_DIR` 本地卷。

## 数据模型

新增迁移 `000008_user_avatars`：

```sql
ALTER TABLE users ADD COLUMN avatar_path TEXT;
```

- `avatar_path` 保存相对路径，例如 `avatars/<32位随机hex>.png`。
- `schema.sql` 同步加列。
- 对外 JSON 使用 `avatar_url`：路径非空时为 `/uploads/<avatar_path>`，否则为 `null`。

## 接口

### `POST /api/account/avatar`

- 仅登录用户；走现有 CSRF 与非 GET 校验。
- `multipart/form-data`，字段名 `file`。
- 限制：文件 ≤ 2MB，请求体上限按 multipart 开销放宽到 3MB；只接受可解码的 PNG/JPEG；先用 `image.DecodeConfig` 检查宽高 32–1024，再完整解码，避免解压炸弹。
- 服务端解码 → 重编码 PNG（保留 alpha、去除 EXIF/元数据）→ 写入 `UPLOAD_DIR/avatars/<hex>.png`。
- 返回 `201 {"avatar_url": "/uploads/avatars/....png"}`。
- 新文件写成功后才删除旧头像文件；失败保留原头像并返回 400/413/415。
- 审计 `account.avatar.updated`（只记路径，不记图片内容）。

### `DELETE /api/account/avatar`

- 仅登录用户；删除数据库路径与磁盘文件。
- 幂等：没有头像时仍返回 `204`。
- 审计 `account.avatar.deleted`。

### 静态访问

- 挂载 `/uploads/*` 到 `UPLOAD_DIR`，只读，无目录列表，`X-Content-Type-Options: nosniff`，长缓存（文件名含随机串）。
- 头像公开可读；文件名不可枚举。

### 响应字段

在以下位置增加 `avatar_url`：

- `GET /api/auth/me` 的 `user`
- `POST /api/auth/login` 的 `user`
- `POST /api/auth/register` 的 `user`
- `GET /api/teams/{id}/members` 的每个成员
- `GET /api/admin/users` 的每个用户

## 存储与校验

新增 `internal/avatar`（或等价的小包）负责：

- `Save(dir string, src io.Reader) (relPath string, err error)`：限流读取、`DecodeConfig` 校验尺寸、`image.Decode`、保留原比例、重编码 PNG、原子写入（临时文件 + rename）。
- `Remove(dir, relPath string) error`：路径必须在 `avatars/` 下，拒绝 `..`。
- 文件名为 `crypto/rand` 16 字节 hex。

错误分类：

- 未登录 → 401
- 请求体过大 → 413
- 无法解码 / 非 PNG/JPEG → 415
- 尺寸越界 → 400
- 磁盘写入失败 → 500（保留旧头像）

## 前端

### 共享组件

`web/src/components/Avatar.tsx`：

- 入参：`username`、`avatarUrl?: string | null`、`size?: 'sm' | 'md' | 'lg'`。
- 有图：圆形 `<img>`，`object-cover`，`alt` 为用户名的头像。
- 无图：用户名首字符 + 稳定颜色（按用户名 hash 选一组预设色）。
- 统一圆角、边框、尺寸。

### 账号设置页

新增 `/account/profile`：

- 显示当前头像、用户名、角色。
- 文件选择 + 上传按钮；上传中禁用；成功后刷新 `me` 查询并显示新头像。
- 「移除头像」按钮；成功/失败提示。
- 顶部用户区与「修改密码」旁边增加「账号设置」入口；头像本身也可点击进入。

### 展示位置

- `AppShell` 顶部用户区：`Avatar size="sm"` + 用户名。
- `PlayTeamPage` 成员列表：`Avatar size="sm"` + 用户名 + 角色。
- `UsersPage` 用户表：头像列 + 用户名。
- `PasswordPage` 保持现有功能；账号设置页与它同属 `/account`。

### 类型

- `Me.user`、`TeamMember`、`AdminUser` 增加 `avatar_url: string | null`。
- 新增 `accountApi.uploadAvatar(file: File)` / `removeAvatar()`。
- 上传使用 `fetch` + `FormData`，由浏览器设置 multipart boundary；请求头带现有 CSRF token（`api.ts` 暴露一个 `apiUpload` 或等价函数）。

## 兼容与迁移

- 迁移只加可空列，旧数据无需回填；旧客户端忽略新字段。
- 现有 `teams.logo_path` 保持不动，下一轮队标/赛事图标复用上传基础设施。
- E2E/单元测试中的 `Me`、成员、用户列表 fixture 需要补 `avatar_url: null`。

## 测试

后端：

1. 未登录上传 → 401；有 session 无 CSRF → 403。
2. 上传合法 PNG → 201、文件存在、`me` 返回 `avatar_url`。
3. 上传 JPEG → 201 且落盘为 PNG。
4. 上传文本/伪造图片 → 415；超过 2MB → 413；尺寸 <32 或 >1024 → 400。
5. 替换头像会删除旧文件；删除头像返回 204 且文件消失；重复删除仍 204。
6. 成员列表与管理端用户列表包含 `avatar_url`。
7. `avatar` 包路径守卫拒绝 `../`。

前端：

1. `Avatar` 有图/无图首字母/尺寸。
2. `ProfilePage` 上传成功刷新、移除成功、错误提示。
3. `AppShell` 头像入口指向 `/account/profile`。
4. 队伍成员与管理端用户列表显示头像。
5. `pnpm -C web test`、`pnpm -C web build`、`pnpm -C web lint` 全绿。

部署后实测上传 PNG，确认顶部与成员列表可见。

## 风险

- 公开静态目录若配置错误可能暴露其它文件：只挂载 `UPLOAD_DIR`，生成文件名，校验相对路径。
- 重编码 PNG 可能让照片体积偏大：限制输入 2MB/1024px；后续可加 JPEG 输出或压缩。
- 头像替换的并发请求可能留下孤儿文件：以最后成功写入为准，定期清理可后续再做。
