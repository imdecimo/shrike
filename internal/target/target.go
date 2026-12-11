package target

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/decimo/shrike/internal/store/db"
)

const (
	nameMaxLen        = 64
	imageMaxLen       = 255
	envValueMaxLen    = 1024
	defensePointsMax  = 1000
	attackPointsMax   = 1000
	cpuLimitMin       = 0.1
	cpuLimitMax       = 8.0
	orderIndexMax     = math.MaxInt32
	memoryMBMin       = 64
	memoryMBMax       = 8192
	pidsLimitMin      = 16
	pidsLimitMax      = 4096
	internalPortMax   = 65535
	checkerPathMaxLen = 255
)

var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// FieldError is one field-level problem in a target definition. It has the
// same JSON shape as httpapi's error fields so the API can pass it straight
// through to the client.
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// Input is the validated, storage-independent shape of a target. CheckerPath
// is relative to CHECKER_DIR; FlagFilePath is an absolute path inside the
// target container.
type Input struct {
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	Image         string            `json:"image"`
	InternalPort  int               `json:"internal_port"`
	Env           map[string]string `json:"env"`
	FlagDelivery  string            `json:"flag_delivery"`
	FlagFilePath  string            `json:"flag_file_path"`
	CheckerType   string            `json:"checker_type"`
	CheckerPath   string            `json:"checker_path"`
	CheckerConfig []byte            `json:"checker_config"`
	CPULimit      float64           `json:"cpu_limit"`
	MemoryMB      int               `json:"memory_mb"`
	PIDsLimit     int               `json:"pids_limit"`
	AttackPoints  int               `json:"attack_points"`
	DefensePoints *int              `json:"defense_points"`
	Enabled       bool              `json:"enabled"`
	OrderIndex    int               `json:"order_index"`
	SSHEnabled    bool              `json:"ssh_enabled"`
	SSHPort       int               `json:"ssh_port"`
	SSHUser       string            `json:"ssh_user"`
}

// FromDB converts a stored target row into Input. Malformed JSON is left for
// ValidateDB to report.
func FromDB(t db.Target) Input {
	in := Input{
		Name:          t.Name,
		Description:   t.Description,
		Image:         t.Image,
		InternalPort:  int(t.InternalPort),
		FlagDelivery:  t.FlagDelivery,
		CheckerType:   t.CheckerType,
		CheckerConfig: t.CheckerConfig,
		MemoryMB:      int(t.MemoryMb),
		PIDsLimit:     int(t.PidsLimit),
		AttackPoints:  int(t.AttackPoints),
		Enabled:       t.Enabled,
		OrderIndex:    int(t.OrderIndex),
		SSHEnabled:    t.SshEnabled,
		SSHUser:       t.SshUser,
	}
	if t.SshPort.Valid {
		in.SSHPort = int(t.SshPort.Int32)
	}
	if t.FlagFilePath.Valid {
		in.FlagFilePath = t.FlagFilePath.String
	}
	if t.CheckerPath.Valid {
		in.CheckerPath = t.CheckerPath.String
	}
	if len(t.Env) > 0 {
		var env map[string]string
		if err := json.Unmarshal(t.Env, &env); err == nil {
			in.Env = env
		}
	}
	if fv, err := t.CpuLimit.Float64Value(); err == nil && fv.Valid {
		in.CPULimit = fv.Float64
	}
	if t.DefensePoints.Valid {
		v := int(t.DefensePoints.Int32)
		in.DefensePoints = &v
	}
	return in
}

// ValidateDB validates a stored target row the same way the API validates a
// request. It is injected into preflight so a row that bypassed the API (or a
// checker script that disappeared) still fails preflight.
func ValidateDB(t db.Target, checkerDir string) []FieldError {
	in := FromDB(t)
	var errs []FieldError
	if len(t.Env) > 0 {
		var env map[string]string
		if err := json.Unmarshal(t.Env, &env); err != nil {
			errs = append(errs, FieldError{Field: "env", Message: "环境变量必须为字符串映射"})
		}
	}
	return append(errs, Validate(in, checkerDir)...)
}

// NormalizeSSH applies the SSH defaults shared by validation and storage. An
// enabled target without a port uses 22; a disabled target stores no port.
func NormalizeSSH(in Input) Input {
	if in.SSHEnabled {
		if in.SSHPort == 0 {
			in.SSHPort = 22
		}
		return in
	}
	in.SSHPort = 0
	if in.SSHUser == "" {
		in.SSHUser = "root"
	}
	return in
}

// Validate checks one target definition against the M1 rules and returns all
// field errors found, in a stable order.
func Validate(in Input, checkerDir string) []FieldError {
	var errs []FieldError
	add := func(field, message string) {
		errs = append(errs, FieldError{Field: field, Message: message})
	}
	in = NormalizeSSH(in)

	name := strings.TrimSpace(in.Name)
	if name == "" {
		add("name", "名称不能为空")
	} else if utf8.RuneCountInString(name) > nameMaxLen {
		add("name", fmt.Sprintf("名称不能超过 %d 个字符", nameMaxLen))
	}
	image := strings.TrimSpace(in.Image)
	if image == "" {
		add("image", "镜像不能为空")
	} else if utf8.RuneCountInString(image) > imageMaxLen {
		add("image", fmt.Sprintf("镜像不能超过 %d 个字符", imageMaxLen))
	}
	if in.InternalPort < 1 || in.InternalPort > internalPortMax {
		add("internal_port", fmt.Sprintf("内部端口需在 1–%d 之间", internalPortMax))
	}
	for key := range in.Env {
		if !envKeyPattern.MatchString(key) {
			add("env", fmt.Sprintf("环境变量名 %q 不合法", key))
			break
		}
	}
	for _, value := range in.Env {
		if utf8.RuneCountInString(value) > envValueMaxLen {
			add("env", fmt.Sprintf("环境变量值不能超过 %d 个字符", envValueMaxLen))
			break
		}
	}

	switch in.FlagDelivery {
	case "file":
		if !path.IsAbs(in.FlagFilePath) {
			add("flag_file_path", "Flag 文件路径必须是容器内绝对路径")
		}
	case "checker":
	case "none":
	default:
		add("flag_delivery", "Flag 投放方式不合法")
	}

	switch in.CheckerType {
	case "script":
		if msg := validateCheckerScript(checkerDir, in.CheckerPath); msg != "" {
			add("checker_path", msg)
		}
	case "builtin_http":
		if _, err := ParseBuiltinHTTP(in.CheckerConfig); err != nil {
			add("checker_config", err.Error())
		}
	default:
		add("checker_type", "Checker 类型不合法")
	}
	if in.FlagDelivery == "checker" && in.CheckerType != "script" {
		add("checker_type", "Flag 由 Checker 判定时 Checker 必须是脚本")
	}

	if math.IsNaN(in.CPULimit) || math.IsInf(in.CPULimit, 0) ||
		in.CPULimit < cpuLimitMin || in.CPULimit > cpuLimitMax {
		add("cpu_limit", fmt.Sprintf("CPU 限制需在 %.1f–%.0f 之间", cpuLimitMin, cpuLimitMax))
	}
	if in.MemoryMB < memoryMBMin || in.MemoryMB > memoryMBMax {
		add("memory_mb", fmt.Sprintf("内存需在 %d–%d MB 之间", memoryMBMin, memoryMBMax))
	}
	if in.PIDsLimit < pidsLimitMin || in.PIDsLimit > pidsLimitMax {
		add("pids_limit", fmt.Sprintf("进程数需在 %d–%d 之间", pidsLimitMin, pidsLimitMax))
	}
	if in.AttackPoints < 0 || in.AttackPoints > attackPointsMax {
		add("attack_points", fmt.Sprintf("攻击分需在 0–%d 之间", attackPointsMax))
	}
	if in.DefensePoints != nil && (*in.DefensePoints < 0 || *in.DefensePoints > defensePointsMax) {
		add("defense_points", fmt.Sprintf("防御分需在 0–%d 之间", defensePointsMax))
	}
	if in.OrderIndex < 0 || in.OrderIndex > orderIndexMax {
		add("order_index", fmt.Sprintf("排序值需在 0–%d 之间", orderIndexMax))
	}
	if in.SSHEnabled {
		if in.SSHPort < 1 || in.SSHPort > 65535 {
			add("ssh_port", "SSH 端口需在 1–65535 之间")
		} else if in.SSHPort == in.InternalPort {
			add("ssh_port", "SSH 端口不能与服务端口相同")
		}
		if strings.TrimSpace(in.SSHUser) == "" || utf8.RuneCountInString(in.SSHUser) > 32 ||
			strings.ContainsAny(in.SSHUser, " \t\r\n:") {
			add("ssh_user", "SSH 用户需为 1–32 个非空白、非冒号字符")
		}
	}
	return errs
}

// validateCheckerScript resolves raw against checkerDir and returns the first
// problem as a message ("" when the script is usable).
func validateCheckerScript(checkerDir, raw string) string {
	if _, err := ResolveCheckerScript(checkerDir, raw); err != nil {
		return err.Error()
	}
	return ""
}

// checkerPathError carries user-facing checker path messages verbatim.
// The sentences start with "Checker", so wrapping them in a plain
// errors.New would trip staticcheck's ST1005.
type checkerPathError string

func (e checkerPathError) Error() string { return string(e) }

// ResolveCheckerScript resolves a checker path relative to CHECKER_DIR and
// returns the symlink-resolved absolute path. Absolute paths and ".." escapes
// are rejected before any filesystem access.
func ResolveCheckerScript(checkerDir, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", checkerPathError("Checker 脚本路径不能为空")
	}
	if utf8.RuneCountInString(raw) > checkerPathMaxLen {
		return "", checkerPathError(fmt.Sprintf("Checker 脚本路径不能超过 %d 个字符", checkerPathMaxLen))
	}
	if filepath.IsAbs(raw) {
		return "", checkerPathError("Checker 脚本路径必须是相对 CHECKER_DIR 的路径")
	}
	cleaned := filepath.Clean(raw)
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(os.PathSeparator)) {
		return "", checkerPathError("Checker 脚本路径不能越出 CHECKER_DIR")
	}

	base, err := filepath.Abs(checkerDir)
	if err != nil {
		return "", errors.New("CHECKER_DIR 配置无效")
	}
	candidate := filepath.Join(base, cleaned)
	if !withinDir(base, candidate) {
		return "", checkerPathError("Checker 脚本路径不能越出 CHECKER_DIR")
	}
	// Resolve symlinks so a link inside CHECKER_DIR cannot point outside it.
	resolvedBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		resolvedBase = base
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", checkerPathError("Checker 脚本不存在")
	}
	if !withinDir(resolvedBase, resolved) {
		return "", checkerPathError("Checker 脚本路径不能越出 CHECKER_DIR")
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", checkerPathError("Checker 脚本不存在")
	}
	if !info.Mode().IsRegular() {
		return "", checkerPathError("Checker 脚本必须是普通文件")
	}
	if info.Mode().Perm()&0o111 == 0 {
		return "", checkerPathError("Checker 脚本不可执行")
	}
	return resolved, nil
}

func withinDir(base, candidate string) bool {
	rel, err := filepath.Rel(base, candidate)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}
