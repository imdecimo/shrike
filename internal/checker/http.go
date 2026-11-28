package checker

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/decimo/shrike/internal/target"
)

// HTTP is the builtin_http checker: it substitutes the target's public
// address into the configured URL template and asserts status and body.
type HTTP struct {
	cfg target.BuiltinHTTP
}

// NewHTTP returns a checker for a validated builtin HTTP config.
func NewHTTP(cfg target.BuiltinHTTP) *HTTP {
	return &HTTP{cfg: cfg}
}

func (h *HTTP) Check(ctx context.Context, in Input) Result {
	start := time.Now()
	u := strings.ReplaceAll(h.cfg.URL, "{host}", in.Host)
	u = strings.ReplaceAll(u, "{port}", strconv.Itoa(in.Port))

	timeout := time.Duration(h.cfg.TimeoutMS) * time.Millisecond
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, h.cfg.Method, u, nil)
	if err != nil {
		return Result{Status: StatusError, Message: "构造 HTTP 请求失败", LatencyMS: time.Since(start).Milliseconds()}
	}

	transport := &http.Transport{}
	if h.cfg.TLSSkipVerify {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // 由靶机配置显式开启
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	resp, err := client.Do(req)
	if err != nil {
		return Result{Status: StatusDown, Message: "请求失败: " + err.Error(), LatencyMS: time.Since(start).Milliseconds()}
	}
	defer func() { _ = resp.Body.Close() }()

	expected := false
	for _, code := range h.cfg.ExpectedStatus {
		if resp.StatusCode == code {
			expected = true
			break
		}
	}
	if !expected {
		return Result{
			Status:    StatusDown,
			Message:   fmt.Sprintf("状态码 %d 不在期望列表 %v 中", resp.StatusCode, h.cfg.ExpectedStatus),
			LatencyMS: time.Since(start).Milliseconds(),
		}
	}
	if h.cfg.BodyContains != "" {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return Result{Status: StatusError, Message: "读取响应失败", LatencyMS: time.Since(start).Milliseconds()}
		}
		if !strings.Contains(string(body), h.cfg.BodyContains) {
			return Result{Status: StatusDown, Message: "响应正文缺少期望内容", LatencyMS: time.Since(start).Milliseconds()}
		}
	}
	return Result{Status: StatusOK, Message: "ok", LatencyMS: time.Since(start).Milliseconds()}
}

func (h *HTTP) Put(context.Context, Input) error {
	return errors.New("内置 HTTP Checker 不支持 Flag 注入")
}
