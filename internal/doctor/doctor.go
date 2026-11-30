package doctor

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/docker/docker/client"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/store"
)

type Check struct {
	Name string
	Err  error
}

func Run(ctx context.Context, cfg config.Config, out io.Writer) int {
	checks := Checks(ctx, cfg)
	failed := 0
	for _, c := range checks {
		if c.Err != nil {
			failed++
			_, _ = fmt.Fprintf(out, "[FAIL] %s: %v\n", c.Name, c.Err)
			continue
		}
		_, _ = fmt.Fprintf(out, "[ OK ] %s\n", c.Name)
	}
	if failed > 0 {
		_, _ = fmt.Fprintf(out, "\n%d 项检查失败\n", failed)
		return 1
	}
	_, _ = fmt.Fprintln(out, "\n全部检查通过")
	return 0
}

func Checks(ctx context.Context, cfg config.Config) []Check {
	dbErr := checkDatabase(ctx, cfg.DatabaseURL)
	var migrationsErr error
	if dbErr != nil {
		// checkMigrations would just repeat the same connection failure; keep
		// the entry so the doctor output still lists every check.
		migrationsErr = fmt.Errorf("数据库不可用，跳过迁移检查: %w", dbErr)
	} else if expected, err := store.MigrationsVersion(); err != nil {
		migrationsErr = err
	} else {
		migrationsErr = checkMigrations(ctx, cfg.DatabaseURL, expected)
	}
	return []Check{
		{Name: "config", Err: nil},
		{Name: "database", Err: dbErr},
		{Name: "migrations", Err: migrationsErr},
		{Name: "checker directory", Err: checkDirectory(cfg.CheckerDir)},
		{Name: "port range", Err: validatePortRange(cfg.PortRangeStart, cfg.PortRangeEnd)},
		{Name: "docker", Err: checkDocker(ctx)},
		{Name: "port pool", Err: checkPortPool(ctx, cfg)},
		{Name: "disk space", Err: checkDisk(cfg.UploadDir)},
		{Name: "backup directory", Err: checkBackupDir(os.Getenv("BACKUP_DIR"))},
	}
}

func checkMigrations(ctx context.Context, databaseURL string, expected uint) error {
	pool, err := store.Open(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	var version int64
	var dirty bool
	if err := pool.QueryRow(ctx,
		`SELECT version, dirty FROM schema_migrations LIMIT 1`).Scan(&version, &dirty); err != nil {
		return fmt.Errorf("读取 schema_migrations 失败（是否已迁移？）: %w", err)
	}
	return migrationState(uint(version), expected, dirty)
}

func migrationState(version, expected uint, dirty bool) error {
	if dirty {
		return fmt.Errorf("数据库迁移处于 dirty 状态（version %d），需要人工修复", version)
	}
	if version < expected {
		return fmt.Errorf("数据库迁移落后：当前 %d，期望 %d", version, expected)
	}
	if version > expected {
		return fmt.Errorf("数据库版本 %d 高于程序内嵌的 %d，请升级程序", version, expected)
	}
	return nil
}

func checkBackupDir(dir string) error {
	if dir == "" {
		return nil
	}
	info, err := os.Stat(dir)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("备份目录 %s 不是目录", dir)
		}
		return probeWritable(dir, dir)
	}
	if !os.IsNotExist(err) {
		return fmt.Errorf("备份目录 %s 不可用: %w", dir, err)
	}
	parent := filepath.Dir(dir)
	if _, err := os.Stat(parent); err != nil {
		return fmt.Errorf("备份目录 %s 不存在且父目录不可用: %w", dir, err)
	}
	return probeWritable(dir, parent)
}

func probeWritable(target, dir string) error {
	f, err := os.CreateTemp(dir, ".doctor-backup-*")
	if err != nil {
		return fmt.Errorf("备份目录 %s 不可写（探测 %s）: %w", target, dir, err)
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

func checkDatabase(ctx context.Context, dsn string) error {
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	return pool.Ping(ctx)
}

func checkDirectory(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", path)
	}
	return nil
}

func validatePortRange(start, end int) error {
	if start < 1024 || end > 65535 || start >= end {
		return fmt.Errorf("invalid range %d-%d", start, end)
	}
	return nil
}

func checkDocker(ctx context.Context) error {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := cli.Ping(pingCtx); err != nil {
		return err
	}
	version, err := cli.ServerVersion(pingCtx)
	if err != nil {
		return err
	}
	major, _, _ := strings.Cut(version.Version, ".")
	n, err := strconv.Atoi(major)
	if err != nil {
		return fmt.Errorf("无法解析 Docker 版本 %q", version.Version)
	}
	if n < 24 {
		return fmt.Errorf("docker %s 版本过低，需要 24+", version.Version)
	}
	return nil
}

func checkPortPool(ctx context.Context, cfg config.Config) error {
	pool, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	var used int64
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM port_allocations WHERE port BETWEEN $1 AND $2`,
		cfg.PortRangeStart, cfg.PortRangeEnd).Scan(&used); err != nil {
		return err
	}
	total := int64(cfg.PortRangeEnd - cfg.PortRangeStart + 1)
	if used >= total {
		return fmt.Errorf("端口池 %d-%d 已耗尽", cfg.PortRangeStart, cfg.PortRangeEnd)
	}
	return nil
}

func checkDisk(path string) error {
	target := path
	if _, err := os.Stat(target); err != nil {
		target = "."
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(target, &st); err != nil {
		return err
	}
	free := st.Bavail * uint64(st.Bsize)
	if free < 500*1024*1024 {
		return fmt.Errorf("less than 500MB free at %s", target)
	}
	return nil
}
