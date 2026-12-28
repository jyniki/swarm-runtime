package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type capped struct {
	// Embedding bytes.Buffer would promote ReadFrom and bypass Write when
	// os/exec copies from the child's pipes with io.Copy.
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (o *capped) Bytes() []byte  { return o.buf.Bytes() }
func (o *capped) String() string { return o.buf.String() }

func (o *capped) Write(p []byte) (int, error) {
	n := len(p)
	if n > o.limit-o.buf.Len() {
		o.overflow = true
		p = p[:o.limit-o.buf.Len()]
	}
	o.buf.Write(p)
	return n, nil
}
func baseEnv() []string {
	var env []string
	for _, k := range []string{"HOME", "PATH", "LANG", "TMPDIR", "USER", "LC_ALL", "SSH_AUTH_SOCK"} {
		if x := os.Getenv(k); x != "" {
			env = append(env, k+"="+x)
		}
	}
	return append(env, "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_LFS_SKIP_SMUDGE=1")
}
func childProcess(ctx context.Context, name string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, args...)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 3 * time.Second
	return c
}
func execute(ctx context.Context, dir string, env []string, input []byte, cmd ...string) ([]byte, error) {
	if len(cmd) == 0 {
		return nil, errors.New("no executable")
	}
	c := childProcess(ctx, cmd[0], cmd[1:]...)
	c.Dir = dir
	c.Env = env
	c.Stdin = bytes.NewReader(input)
	out := &capped{limit: 16 << 20}
	er := &capped{limit: 8192}
	c.Stdout = out
	c.Stderr = er
	if e := guardedRun(ctx, c); e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		hint := ""
		if one(filepath.Base(cmd[0]), "git", "layerfs") {
			hint = trim(er.String(), 600)
		}
		return out.Bytes(), fmt.Errorf("%s: %w %s", filepath.Base(cmd[0]), e, hint)
	}
	if out.overflow {
		return nil, errors.New("output exceeded 16 MiB")
	}
	return out.Bytes(), nil
}
func trim(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "?") + "…"
	}
	return s
}
func git(ctx context.Context, dir string, input []byte, args ...string) ([]byte, error) {
	return execute(context.WithValue(ctx, adminCommand{}, true), dir, baseEnv(), input, append([]string{"git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "submodule.recurse=false"}, args...)...)
}
func g(ctx context.Context, dir string, args ...string) (string, error) {
	b, e := git(ctx, dir, nil, args...)
	return strings.TrimSpace(string(b)), e
}
