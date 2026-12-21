package engine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// LayerFS host daemons may outlive the test checkout. Only target a daemon
// whose exact launch command still names the unique run, after all unmounts.
func retireFixtureDaemon(t *testing.T, root string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	mounts, err := exec.CommandContext(ctx, "mount").Output()
	must(t, err)
	if strings.Contains(string(mounts), filepath.Dir(filepath.Dir(filepath.Dir(root)))) {
		t.Fatal("fixture still mounted; refusing to stop daemon")
	}
	list, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,command=").Output()
	must(t, err)
	for _, line := range strings.Split(string(list), "\n") {
		raw, command, ok := strings.Cut(strings.TrimSpace(line), " ")
		command = strings.TrimSpace(command)
		if !ok || !strings.Contains(command, "/layerfs-daemon --config "+root+"/") {
			continue
		}
		pid, e := strconv.Atoi(raw)
		must(t, e)
		if pid <= 1 {
			t.Fatal("invalid daemon PID")
		}
		same := func() bool {
			b, e := exec.CommandContext(ctx, "ps", "-p", raw, "-o", "command=").Output()
			return e == nil && strings.TrimSpace(string(b)) == command
		}
		if !same() {
			continue
		}
		proc, e := os.FindProcess(pid)
		must(t, e)
		defer proc.Release()
		if e = proc.Signal(syscall.SIGTERM); e != nil && !errors.Is(e, os.ErrProcessDone) {
			t.Fatal(e)
		}
		for same() {
			select {
			case <-ctx.Done():
				t.Fatal("fixture daemon still active")
			case <-time.After(80 * time.Millisecond):
			}
		}
		must(t, ctx.Err())
	}
}
