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

1. 校验归档（校验后回到仓库根目录，后面的 compose 命令用相对路径）：

```bash
cd /srv/shrike/backups
sha256sum -c manifest-<ts>.sha256
gzip -t db-<ts>.sql.gz
cd /srv/shrike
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
  -c 'find /data/uploads -mindepth 1 -delete && tar -xzf - -C /data' \
  < uploads-<ts>.tar.gz
```

`/data/uploads` 是 compose 的命名卷挂载点，`rm -rf /data/uploads` 会因 `Resource busy` 失败；这里改为清空卷内容后再解包，效果等同“先删后恢复”，且不依赖宿主机直接访问卷目录。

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
