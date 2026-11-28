package target

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	builtinHTTPMinTimeoutMS = 100
	builtinHTTPMaxTimeoutMS = 60000
	builtinHTTPMaxStatuses  = 10
)

// BuiltinHTTP is the checker_config of a builtin_http checker. The URL is a
// template: {host} and {port} are substituted with the target's public
// address by the checker runner (M2+).
type BuiltinHTTP struct {
	URL            string `json:"url"`
	Method         string `json:"method"`
	ExpectedStatus []int  `json:"expected_status"`
	BodyContains   string `json:"body_contains"`
	TimeoutMS      int    `json:"timeout_ms"`
	TLSSkipVerify  bool   `json:"tls_skip_verify"`
}

// ParseBuiltinHTTP decodes and validates builtin HTTP checker config. The
// returned config is normalized (trimmed URL, upper-case method).
func ParseBuiltinHTTP(raw []byte) (BuiltinHTTP, error) {
	var cfg BuiltinHTTP
	if len(bytes.TrimSpace(raw)) == 0 {
		return cfg, errors.New("缺少内置 HTTP 配置")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("配置格式错误：%w", err)
	}
	cfg.URL = strings.TrimSpace(cfg.URL)
	cfg.Method = strings.ToUpper(strings.TrimSpace(cfg.Method))

	if !strings.HasPrefix(cfg.URL, "http://") && !strings.HasPrefix(cfg.URL, "https://") {
		return cfg, errors.New("URL 必须以 http:// 或 https:// 开头")
	}
	if !strings.Contains(cfg.URL, "{host}") {
		return cfg, errors.New("URL 必须包含 {host} 占位符")
	}
	if !strings.Contains(cfg.URL, "{port}") {
		return cfg, errors.New("URL 必须包含 {port} 占位符")
	}
	switch cfg.Method {
	case "GET", "POST", "HEAD":
	default:
		return cfg, errors.New("请求方法必须是 GET、POST 或 HEAD")
	}
	if n := len(cfg.ExpectedStatus); n < 1 || n > builtinHTTPMaxStatuses {
		return cfg, fmt.Errorf("期望状态码需为 1–%d 个", builtinHTTPMaxStatuses)
	}
	for _, status := range cfg.ExpectedStatus {
		if status < 100 || status > 599 {
			return cfg, errors.New("期望状态码需在 100–599 之间")
		}
	}
	if cfg.TimeoutMS < builtinHTTPMinTimeoutMS || cfg.TimeoutMS > builtinHTTPMaxTimeoutMS {
		return cfg, fmt.Errorf("超时需在 %d–%d 毫秒之间", builtinHTTPMinTimeoutMS, builtinHTTPMaxTimeoutMS)
	}
	return cfg, nil
}
