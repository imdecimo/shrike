# 备份与恢复

## 前提

- 仓库部署在 `/srv/shrike`，compose 文件为 `/srv/shrike/deploy/docker-compose.yml`，备份目录示例为 `/srv/shrike/backups`。下文命令全部使用绝对路径，可以在任意目录执行。
- 恢复前先保住 `deploy/.env`，尤其是 `SECRET_KEY`：数据库里的 Flag 以 AES-256-GCM 密文保存，密钥由 `SECRET_KEY` 经 HKDF-SHA256 派生；换成别的 `SECRET_KEY` 后，备份里的 Flag 密文将无法解密。把 `/srv/shrike/deploy/.env` 另存到密码管理器或离线介质，不要只留在同一台主机上。
- Caddy 的证书数据在 `caddy-data` 卷里，丢失后可重新签发，不必备份。
- 恢复会覆盖数据库与上传目录；执行前先按“备份”一节对当前状态做一次备份。

## 备份

```bash
COMPOSE_FILE=/srv/shrike/deploy/docker-compose.yml BACKUP_DIR=/srv/shrike/backups \
  /srv/shrike/deploy/backup.sh
```

产物：

- `db-<ts>.sql.gz`：`pg_dump` 的纯 SQL，已用 `gzip -t` 校验。
- `uploads-<ts>.tar.gz`：平台容器 `/data/uploads` 的归档，已用 `tar -tzf` 校验。
- `manifest-<ts>.sha256`：两个归档的校验和。

三个产物是一套：只有 `manifest-<ts>.sha256` 写出后才算备份成功。失败的一轮只删除**本轮自己**已改名的文件（不会碰其它进程已提交的备份集），最终目录里不会留下改好名的 `db-*` 或 `uploads-*` 半套件。安装 `flock` 时，重叠的备份会快速失败并报“另一个备份正在运行”；没有 `flock` 的宿主机只打印警告后继续，因此不要安排重叠的备份任务。

脚本以 `umask 077` 运行：新建的 `BACKUP_DIR` 为 `0700`，归档与 manifest 为 `0600`。保留策略：`RETENTION_DAYS`（默认 14）天前的 `db-*`、`uploads-*`、`manifest-*` 与 `*.tmp` 会被删除，备份目录里的其它文件不受影响。建议把 `BACKUP_DIR` 放到独立磁盘并纳入主机级异地备份。

## 恢复

先提醒一句：恢复应安排在两轮之间。备份是某一时刻的快照，正在运行的靶机容器与快照之后的提交、比分可能对不上，恢复会丢掉快照之后的所有写入。

把 `<ts>` 换成要恢复的时间戳（例如 `20261130-191747`），然后整段执行。路径全是绝对路径，不依赖当前目录：

```bash
set -euo pipefail

# 1. 校验归档（manifest 里是相对文件名，所以在备份目录内校验）
( cd /srv/shrike/backups && sha256sum -c manifest-<ts>.sha256 && gzip -t db-<ts>.sql.gz )

# 2. 停平台，避免恢复过程中有写入（postgres 保持运行）
docker compose -f /srv/shrike/deploy/docker-compose.yml stop platform caddy

# 3. 恢复数据库：清空并重建 public schema 与导入放在同一个事务里，
#    任何一步失败都整体回滚，不会留下空库。
{ echo 'DROP SCHEMA public CASCADE; CREATE SCHEMA public;'; \
  gunzip -c /srv/shrike/backups/db-<ts>.sql.gz; } | \
  docker compose -f /srv/shrike/deploy/docker-compose.yml exec -T postgres \
  psql -U shrike -d shrike --single-transaction -v ON_ERROR_STOP=1

# 4. 恢复上传目录：先清空卷内容再解包（/data/uploads 是命名卷挂载点，
#    `rm -rf /data/uploads` 会因 Resource busy 失败）。解包中途失败会留下部分内容，
#    所以执行前务必先做一份当前备份。
docker compose -f /srv/shrike/deploy/docker-compose.yml run --rm --no-deps \
  -T --entrypoint sh platform \
  -c 'find /data/uploads -mindepth 1 -delete && tar -xzf - -C /data' \
  < /srv/shrike/backups/uploads-<ts>.tar.gz

# 5. 启动并等待平台健康（最多 60 秒），再跑自检
docker compose -f /srv/shrike/deploy/docker-compose.yml up -d
for _ in $(seq 1 30); do
  if docker compose -f /srv/shrike/deploy/docker-compose.yml exec -T platform \
    /platform healthcheck >/dev/null 2>&1; then
    break
  fi
  sleep 2
done
docker compose -f /srv/shrike/deploy/docker-compose.yml exec platform /platform doctor
```

6. 验证：登录管理端，确认赛事、队伍、靶机、比分与备份前一致；打开最近一次导出核对分数。

说明：

- 第 3 步用 `--single-transaction` + `ON_ERROR_STOP=1`：gunzip 或 psql 中途出错时整个事务回滚，数据库保持恢复前状态，不会出现 schema 已清空却没有数据的情况。
- 第 4 步在平台容器停止后执行；`docker compose run` 复用同一套卷与环境变量。
- 恢复后若 Flag 无法解密（选手端显示异常、Checker 报错），先检查 `deploy/.env` 里的 `SECRET_KEY` 是否与备份时一致。

### 换机恢复

换到一台新宿主机时，恢复流程不变，但镜像与靶机容器都要重新准备：

1. 拉取基础镜像：`docker compose -f /srv/shrike/deploy/docker-compose.yml pull postgres caddy`；平台镜像在宿主机上 `docker compose -f /srv/shrike/deploy/docker-compose.yml build platform`（或导入离线镜像）。靶机镜像不会随 Compose 恢复，先确认每个赛事的靶机镜像可拉取，必要时逐个 `docker pull`。
2. 按上一节的第 1–5 步导入数据库与上传目录并启动平台；`deploy/.env` 里的 `SECRET_KEY`、`POSTGRES_PASSWORD`、端口池与备份时保持一致。
3. 恢复后靶机容器一个都不在新宿主机上——从宿主机看是全部停止（`stopped`），数据库里仍只是备份时的旧状态，不要把它当作“在运行”。平台启动会自动对账 `ready/running/paused/finished` 赛事：缺失容器被标成 `error`（`容器不存在`），已退出的标成 `stopped`。
4. 重建容器：对 `ready/running/paused` 赛事先 `POST /api/admin/events/<id>/gameboxes/reconcile` 看清缺口，再 `POST /api/admin/events/<id>/gameboxes/provision` 重建 `pending`/`error` 实例；`stopped` 实例不会被 provision 复活，需要逐个 `POST /api/admin/gameboxes/<id>/reset`。`finished` 赛事要先重新开启才能 provision/reset。
5. 验证：在运维台总览核对赛事状态与靶机数量，再挑一个靶机从选手入口访问，确认 `PUBLIC_HOST:端口` 可达。

## 定时备份

在宿主机 crontab 中：

```cron
30 3 * * * cd /srv/shrike && BACKUP_DIR=/srv/shrike/backups deploy/backup.sh >> /var/log/shrike-backup.log 2>&1
```
