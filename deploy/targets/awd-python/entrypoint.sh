#!/bin/sh
set -eu

SSH_USER=${SSH_USER:-root}
: "${SSH_PASSWORD:?SSH_PASSWORD required}"
SSH_PORT=${SSH_PORT:-22}
APP_PORT=${PORT:-8080}

if [ "$SSH_USER" != "root" ]; then
  id "$SSH_USER" >/dev/null 2>&1 || adduser -D -s /bin/sh "$SSH_USER"
fi
echo "$SSH_USER:$SSH_PASSWORD" | chpasswd

# The app directory is owned by the SSH user so the team can patch source.
chown -R "$SSH_USER":"$SSH_USER" /app
chmod 755 /app /app/app.py

mkdir -p /run/sshd /var/log/supervisor /var/run
ssh-keygen -A
sed -i "s/^#*Port .*/Port $SSH_PORT/" /etc/ssh/sshd_config
grep -q '^PasswordAuthentication' /etc/ssh/sshd_config \
  && sed -i 's/^PasswordAuthentication.*/PasswordAuthentication yes/' /etc/ssh/sshd_config \
  || echo 'PasswordAuthentication yes' >> /etc/ssh/sshd_config
ROOT_LOGIN=prohibit-password
[ "$SSH_USER" = "root" ] && ROOT_LOGIN=yes
grep -q '^PermitRootLogin' /etc/ssh/sshd_config \
  && sed -i "s/^PermitRootLogin.*/PermitRootLogin $ROOT_LOGIN/" /etc/ssh/sshd_config \
  || echo "PermitRootLogin $ROOT_LOGIN" >> /etc/ssh/sshd_config

export PORT="$APP_PORT"
exec /usr/bin/supervisord -c /etc/supervisord.conf
