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

脚本以 `umask 077` 运行：新建的 `BACKUP_DIR` 为 `0700`，归档与 manifest 为 `0600`。保留策略：`RETENTION_DAYS`（默认 14）天前的 `db-*`、`uploads-*`、`manifest-*` 与 `*.tmp` 会被删除，备份目录里的其它文件不受影响。建议把 `BACKUP_DIR` 放到独立磁盘并纳入主机级异地备份。

## 恢复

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

## 定时备份

在宿主机 crontab 中：

```cron
30 3 * * * cd /srv/shrike && BACKUP_DIR=/srv/shrike/backups deploy/backup.sh >> /var/log/shrike-backup.log 2>&1
```
