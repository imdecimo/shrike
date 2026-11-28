package doctor

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"syscall"

	"github.com/decimo/awd-arena/internal/config"
	"github.com/decimo/awd-arena/internal/store"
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
	return []Check{
		{Name: "config", Err: nil},
		{Name: "database", Err: checkDatabase(ctx, cfg.DatabaseURL)},
		{Name: "checker directory", Err: checkDirectory(cfg.CheckerDir)},
		{Name: "port range", Err: validatePortRange(cfg.PortRangeStart, cfg.PortRangeEnd)},
		{Name: "docker socket", Err: checkDockerSocket()},
		{Name: "disk space", Err: checkDisk(cfg.UploadDir)},
	}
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

func checkDockerSocket() error {
	host := os.Getenv("DOCKER_HOST")
	if host == "" {
		host = "unix:///var/run/docker.sock"
	}
	u, err := url.Parse(host)
	if err != nil {
		return err
	}
	if u.Scheme != "unix" {
		return fmt.Errorf("only unix:// docker socket is supported in M0, got %s", host)
	}
	info, err := os.Stat(u.Path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("%s is not a socket", u.Path)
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
