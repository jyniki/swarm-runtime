package engine

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"

	"github.com/jyniki/swarm-runtime/internal/workspace"
)

func (res Result) validWorkerWorkspace(write []string) bool {
	if res.Engine == "layerfs" && len(write) > 0 {
		return layerCommitID.MatchString(res.Checkpoint)
	}
	return one(res.Engine, "git", "layerfs") && res.Checkpoint == ""
}

type workerWorkspace struct {
	repo              *Run
	dir, output, tree string
	mount             *Layer
}

func (w *workerWorkspace) engine() string {
	if w.mount != nil {
		return "layerfs"
	}
	return "git"
}
func (w *workerWorkspace) close() error {
	var err error
	if w.mount != nil {
		err = w.mount.close()
	}
	return errors.Join(err, removeWT(w.repo, w.dir))
}
func prepareWorkerWorkspace(ctx context.Context, c Config, r *Run, t Task, a *Attempt) (*workerWorkspace, error) {
	dir, err := worktree(ctx, c, r, a)
	if err != nil {
		return nil, err
	}
	w := &workerWorkspace{repo: r, dir: dir, output: dir}
	if err = w.prepare(ctx, c, t, a); err != nil {
		return nil, errors.Join(err, w.close())
	}
	return w, nil
}
func (w *workerWorkspace) prepare(ctx context.Context, c Config, t Task, a *Attempt) error {
	if err := applyInputs(ctx, w.repo, t, w.dir, false); err != nil {
		return err
	}
	tree, err := g(ctx, w.dir, "write-tree")
	if err != nil {
		return err
	}
	if !hashRE.MatchString(tree) {
		return errors.New("invalid workspace tree")
	}
	w.tree = tree
	if err = workspace.CheckTree(w.dir); err != nil {
		return err
	}
	_, lfErr := exec.LookPath("layerfs")
	if c.Workspace == "layerfs" || (c.Workspace == "auto" && lfErr == nil && len(t.Write) > 0) {
		l := &Layer{
			root:    filepath.Join(runDir(w.repo.ID), "lf"),
			project: "pool/p" + tree[:24],
			branch:  "w" + a.ID,
			path:    filepath.Join(attemptDir(w.repo, a), "mount"),
		}
		if err = l.prepare(ctx, w.dir); err != nil {
			return fmt.Errorf("layerfs: %w", err)
		}
		w.mount, w.output = l, l.path
	}
	return nil
}
func (w *workerWorkspace) candidate(ctx context.Context, t Task, a *Attempt, ret *Result) error {
	head, err := g(ctx, w.dir, "rev-parse", "HEAD")
	if err != nil || head != w.repo.Request.Base {
		return errors.New("task changed Git HEAD")
	}
	delta, b, err := diff(ctx, w.dir, w.output, w.tree, t.Write)
	if err != nil {
		return err
	}
	if len(t.Write) > 0 && len(b) == 0 {
		return errors.New("writer produced no change")
	}
	if len(b) == 0 {
		ret.Files, ret.Hash = delta.Files, delta.Hash
		return nil
	}
	if w.mount != nil {
		checkpoint, err := w.mount.call(ctx, "workspace", "commit", "host:"+w.mount.branch, "-m", a.ID)
		if err != nil {
			return err
		}
		id, _ := checkpoint["commit"].(string)
		if !layerCommitID.MatchString(id) {
			return errors.New("layerfs: invalid checkpoint receipt")
		}
		ret.Checkpoint = id
	}
	patch := filepath.Join(attemptDir(w.repo, a), "candidate.patch")
	if err := atomicFile(patch, b); err != nil {
		return err
	}
	ret.Files, ret.Hash, ret.Patch = delta.Files, delta.Hash, patch
	return nil
}
