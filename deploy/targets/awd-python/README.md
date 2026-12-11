# AWD 防守型参考靶机（Python + supervisor + SSH）

这是给「选手 SSH 进去改代码、重启服务」用的镜像模板。平台只负责容器、端口、SSH 凭据、Flag、Checker 与计分；**镜像必须自己保证源码可编辑、服务可重启**。

## 结构

```text
awd-python/
├── Dockerfile
├── entrypoint.sh          # 注入 SSH 用户/密码，启动 supervisor
├── supervisord.conf       # PID 1：web + sshd 子进程
└── app/app.py             # 源码，属主 ctf，可被选手修改
```

- PID 1 是 `supervisord`；Web 与 sshd 是子进程。
- `/app` 属主 `ctf`，选手可改 `app.py`。
- `supervisorctl restart web` 只重启 Web，容器不退出。
- `app.py` 故意留了一个 `/read?path=/flag` 路径穿越，作为“漏洞 → 补丁 → 重启”的演示；Checker 只检查 `GET /`。

## 构建与加载

远程 Docker 通常不能访问 Docker Hub，需在本机构建后传输：

```bash
cd deploy/targets/awd-python
docker build -t awd-python:1 .

# 传到部署主机（按实际 SSH 凭据）
docker save awd-python:1 | gzip -1 | ssh aurora@192.168.239.92 'gunzip | docker load'
```

## 靶机配置

在赛事「题目·靶机」中：

| 字段 | 值 |
|---|---|
| image | `awd-python:1` |
| internal_port | `8080` |
| ssh_enabled | 开启 |
| ssh_port | `22` |
| ssh_user | `ctf` |
| flag_delivery | `file` |
| flag_file_path | `/flag` |
| checker_type | `builtin_http` |
| checker_config | `{"url":"http://{host}:{port}/","method":"GET","expected_status":[200],"timeout_ms":2000}` |

平台会为每个 gamebox 注入 `SSH_USER` / `SSH_PASSWORD` / `SSH_PORT`，并额外分配一个宿主机 SSH 端口。

## 选手防守流程

```bash
# 从 /play 靶机卡片复制
ssh ctf@192.168.239.92 -p <ssh_port>

# 看源码
cat /app/app.py

# 修漏洞（例如限制 /read 只能读 /app 下的文件）
vi /app/app.py

# 只重启 Web，容器不退出
supervisorctl restart web
supervisorctl status

# 本地确认服务
curl -s http://127.0.0.1:8080/
```

- **不要 `kill PID 1`**：容器会退出，平台不会自动拉起。
- **不要随便在运维台重置**：重置会恢复镜像初始状态，补丁丢失。
- 改完代码必须重启 `web` 才生效；sshd 不需要重启。

## 演示漏洞与补丁

初始版本允许：

```bash
curl 'http://<target_host>:<port>/read?path=/flag'
```

选手应把 `/read` 限制在 `/app` 目录内或删除该端点，然后 `supervisorctl restart web`。Checker 始终只检查 `/`，所以补丁期间只要 Web 能重新起来，防守分不受影响。

## 镜像契约

- 源码在镜像内，解释型语言或带运行时；不要只放编译后的单二进制。
- PID 1 是 supervisor；Web 是子进程，可单独重启。
- 应用目录对 `SSH_USER` 可写；服务进程以同一用户运行。
- 读取 `SSH_USER` / `SSH_PASSWORD` / `SSH_PORT`，设置密码并启动 sshd。
- 固定 Flag 路径（本模板 `/flag`），由平台写入。
- 不使用 `privileged`、不挂载宿主目录、不访问 `docker.sock`。
- 不依赖容器 restart 策略自愈；服务挂掉由 supervisor 重启子进程。
