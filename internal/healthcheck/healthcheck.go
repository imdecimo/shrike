package healthcheck

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

const requestTimeout = 3 * time.Second

// URL 把 HTTP_ADDR 换算成容器内可回连的 /readyz 地址。
// 监听在通配地址（":8080"、"0.0.0.0:8080"、"[::]:8080"）时回连 loopback，
// 因为 distroless 镜像里没有 shell/curl，健康检查只能由二进制自己发起。
func URL(httpAddr string) (string, error) {
	host, port, err := net.SplitHostPort(httpAddr)
	if err != nil {
		return "", fmt.Errorf("invalid HTTP_ADDR %q: %w", httpAddr, err)
	}
	if port == "" {
		return "", fmt.Errorf("invalid HTTP_ADDR %q: missing port", httpAddr)
	}
	switch host {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/readyz", nil
}

// Run 发起一次 GET，仅当返回 200 时视为健康。
func Run(ctx context.Context, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: requestTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: unexpected status %d", url, resp.StatusCode)
	}
	return nil
}
