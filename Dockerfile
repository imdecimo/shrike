FROM node:22-alpine AS web
WORKDIR /app/web
ENV COREPACK_ENABLE_DOWNLOAD_PROMPT=0
RUN corepack enable && corepack prepare pnpm@9.15.9 --activate
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /app/internal/webui/dist ./internal/webui/dist
RUN CGO_ENABLED=0 go build -trimpath -o /out/platform ./cmd/server

FROM alpine:3.22
RUN apk add --no-cache ca-certificates python3 bash \
    && addgroup -S -g 10001 shrike \
    && adduser -S -u 10001 -G shrike shrike \
    && mkdir -p /data/uploads \
    && chown -R shrike:shrike /data
COPY --from=build /out/platform /platform
EXPOSE 8080
USER shrike
ENTRYPOINT ["/platform"]
