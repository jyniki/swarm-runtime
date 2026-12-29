package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/jyniki/swarm-runtime/internal/workspace"
)

var layerCommitID = regexp.MustCompile(`^[a-f0-9]{66}$`)

type Layer struct{ root, project, branch, path string }

func (l Layer) call(ctx context.Context, args ...string) (map[string]any, error) {
	b, e := execute(context.WithValue(ctx, adminCommand{}, true), "", append(baseEnv(), "LAYERFS_ROOT="+l.root, "LAYERFS_CALLER=swarm_"+l.branch), nil, append(append([]string{"layerfs"}, args...), "--json")...)
	if e != nil {
		return nil, e
	}
	var v map[string]any
	return v, json.Unmarshal(b, &v)
}
func (l Layer) close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, e := l.call(ctx, "workspace", "unmount", "host:"+l.branch, "--discard")
	return e
}

func (l Layer) prepare(ctx context.Context, gitDir string) error {
	if e := os.MkdirAll(l.path, 0700); e != nil {
		return e
	}
	unlock, e := lockFile(ctx, filepath.Join(filepath.Dir(l.root), "lf.lock"))
	if e != nil {
		return e
	}
	defer unlock()
	if _, e = os.Stat(filepath.Join(l.root, ".ready")); os.IsNotExist(e) {
		if _, e = l.call(ctx, "home", "init"); e != nil {
			return e
		}
		if _, e = l.call(ctx, "store", "create", "pool"); e != nil {
			return e
		}
		if e = atomicFile(filepath.Join(l.root, ".ready"), []byte("ready")); e != nil {
			return e
		}
	}
	mark := filepath.Join(l.root, filepath.Base(l.project)+".ready")
	if _, e = os.Stat(mark); os.IsNotExist(e) {
		src := filepath.Join(filepath.Dir(l.path), "seed")
		if e = os.Mkdir(src, 0700); e != nil {
			return e
		}
		defer os.RemoveAll(src)
		if e = workspace.CopyTree(gitDir, src); e != nil {
			return e
		}
		if _, e = l.call(ctx, "project", "init", l.project, src); e != nil {
			return e
		}
		if e = atomicFile(mark, []byte("ready")); e != nil {
			return e
		}
	}
	for _, args := range [][]string{{"branch", "fork", l.project, l.branch, "main"}, {"workspace", "mount", l.project, l.branch, "--host", "--path", l.path}} {
		if _, e = l.call(ctx, args...); e != nil {
			return e
		}
	}
	return nil
}
