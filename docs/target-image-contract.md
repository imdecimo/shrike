# 靶机镜像契约（AWD 防守型）

平台对靶机镜像是黑盒：它只配置 `image`、`internal_port`、`ssh_enabled/ssh_port/ssh_user`、`flag_file_path`、checker，并注入 `SSH_USER/SSH_PASSWORD/SSH_PORT`。**镜像必须自己提供可编辑源码和可重启的服务**，否则 SSH 只能看、不能修，防守就退化为“别把服务弄挂”。

## 必须满足

1. **源码在镜像内**
   - 使用解释型语言（Python/Node/PHP 等），或带完整运行时的项目。
   - 不要只放编译后的单二进制；否则选手无法修改逻辑。
2. **PID 1 是 supervisor**
   - supervisord / s6 / 自定义 supervisor 均可。
   - Web 服务是子进程，可执行 `supervisorctl restart web`（或等价命令）单独重启。
   - 容器不能因为 Web 退出而退出。
3. **应用目录对 SSH 用户可写**
   - 例如 `/app` 属主为 `ctf`，服务进程也以 `ctf` 运行。
   - 选手可以编辑源码、配置、模板。
4. **SSH 约定**
   - 读取 `SSH_USER`、`SSH_PASSWORD`、`SSH_PORT`。
   - 确保用户存在、设置密码、sshd 监听 `SSH_PORT`。
   - 至少允许该用户密码登录（平台发放的是随机密码）。
5. **Flag 与 Checker**
   - 平台按 `flag_file_path` 写入 Flag；应用应从该路径读取。
   - Checker 只检查服务端口；补丁期间短暂重启可以接受，但不能让容器退出。
6. **安全边界**
   - 不使用 `privileged`、不挂载宿主目录、不访问 `/var/run/docker.sock`。
   - 不依赖容器 restart 策略自愈；服务进程由 supervisor 管理。

## 反例（当前常见的错误写法）

- 单 Go 二进制作为 PID 1，镜像里没有源码。
- 服务就是 PID 1，`kill` 或重启即容器退出。
- `/app` 只读或属主 root，SSH 用户无法修改。
- 用容器 `restart: always` 代替 supervisor；平台的重置会恢复初始镜像，补丁丢失。

## 推荐实现

参考 `deploy/targets/awd-python/`：

- Alpine + Python3 + supervisor + openssh-server
- `supervisord` 作为 PID 1，`web` 与 `sshd` 子进程
- `/app/app.py` 属主 `ctf`，可编辑
- `supervisorctl restart web` 生效
- 演示漏洞 `/read?path=/flag` 与补丁流程

构建与配置见该目录的 `README.md`。

## 平台侧提示

- 靶机表单的 SSH 区域会提示使用源码 + supervisor 镜像。
- 预检只验证镜像可启动、服务端口可访问；不会验证“源码是否可编辑/服务能否重启”，这由镜像契约保证。
- 每次重置会重新创建容器，镜像内的补丁会丢失；防守应在容器内改代码并重启子进程，不要依赖重置。
