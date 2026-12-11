FROM alpine:3.22

# Alpine's default CDN can be slow/blocked in some networks; switch to a mirror
# before installing. Remove the sed if your network reaches dl-cdn directly.
RUN sed -i 's/dl-cdn.alpinelinux.org/mirrors.aliyun.com/g' /etc/apk/repositories \
    && apk add --no-cache python3 supervisor openssh-server bash

RUN mkdir -p /app /var/log/supervisor /run/sshd \
    && adduser -D -s /bin/sh ctf \
    && chown -R ctf:ctf /app

COPY app/app.py /app/app.py
COPY supervisord.conf /etc/supervisord.conf
COPY entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh && chown -R ctf:ctf /app

ENV PYTHONWARNINGS=ignore

EXPOSE 8080 22

CMD ["/entrypoint.sh"]
