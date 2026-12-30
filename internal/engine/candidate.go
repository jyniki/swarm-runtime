package engine

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jyniki/swarm-runtime/internal/plan"
	"github.com/jyniki/swarm-runtime/internal/recovery"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

// A single configured Git remote may fan out to several push URLs. Check
// before dispatch and again at publication; a Worker may have changed config.
func candidatePushDestination(ctx context.Context, path, remote string) string {
	if !safeID.MatchString(remote) {
		return ""
	}
	urls, err := g(ctx, path, "remote", "get-url", "--push", "--all", remote)
	if err != nil || urls == "" || strings.ContainsAny(urls, "\r\n") {
		return ""
	}
	// Keep the URL (which can contain credentials) out of receipts and diagnostics.
	return digest([]byte(urls))
}

// Both peers must explicitly opt in to an approved Git transport. Never force
// update an existing ref. The receiving side re-diffs against the pinned parent.
func candidateRef(r *Run, a *Attempt) string { return "refs/swarm/candidates/" + a.ID }
func publishCandidate(ctx context.Context, c Config, r *Run, a *Attempt, res *Result, destination string) (err error) {
	remote := c.Publish[r.Request.Project]
	b, e := loadPatch(res.Patch, res.Hash)
	if e != nil {
		return errors.New("missing patch")
	}
	dir, e := worktree(ctx, c, r, a)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, removeWT(r, dir)) }()
	if _, e = git(ctx, dir, b, "apply", "--index", "--binary", "-"); e != nil {
		return e
	}
	tree, e := g(ctx, dir, "write-tree")
	if e != nil {
		return e
	}
	commit, e := g(ctx, dir, "-c", "user.name=Swarm Worker", "-c", "user.email=swarm@example.invalid", "commit-tree", tree, "-p", r.Request.Base, "-m", "Swarm candidate "+a.ID)
	if e != nil {
		return e
	}
	ref := candidateRef(r, a)
	if destination == "" || candidatePushDestination(ctx, dir, remote) != destination {
		return errors.New("candidate push destination changed")
	}
	existing, err := g(ctx, dir, "ls-remote", "--refs", remote, ref)
	if err != nil {
		return errors.New("cannot verify unused candidate ref")
	}
	if existing != "" {
		return errors.New("candidate ref already exists")
	}
	res.GitRef = ref
	res.Commit = commit
	if _, e = g(ctx, dir, "push", "--no-follow-tags", "--recurse-submodules=no", "--force-with-lease="+ref+":", remote, commit+":"+ref); e != nil {
		return fmt.Errorf("publication unconfirmed; inspect %s before retry", ref)
	}
	return nil
}
func confirmPublication(ctx context.Context, path, remote, id string, res Result) bool {
	if !safeID.MatchString(remote) || res.GitRef != "refs/swarm/candidates/"+id || !hashRE.MatchString(res.Commit) || !res.Passed || !hashRE.MatchString(res.Hash) || len(res.Hash) != 64 {
		return false
	}
	row, err := g(ctx, path, "ls-remote", "--refs", remote, res.GitRef)
	if err != nil && ctx.Err() == nil {
		row, err = g(ctx, path, "ls-remote", "--refs", remote, res.GitRef)
	}
	return err == nil && row == res.Commit+"\t"+res.GitRef
}

func fetchCandidate(ctx context.Context, path, remote, id string, res Result) error {
	for read := 0; read < 2; read++ {
		if !confirmPublication(ctx, path, remote, id, res) {
			return fmt.Errorf("%w: published candidate not confirmed", recovery.ErrUnknown)
		}
		_, err := g(ctx, path, "fetch", "--no-tags", "--no-prune", "--no-write-fetch-head", "--no-recurse-submodules", "--refmap=", remote, res.GitRef)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return fmt.Errorf("%w: failed to fetch candidate", recovery.ErrUnknown)
}

func receiveCandidate(ctx context.Context, n Node, r *Run, a *Attempt, res *Result) error {
	t := r.task(a.Task)
	if one(t.Action, "", "jcode") {
		if len(r.ModelPolicy) != 64 || !hashRE.MatchString(r.ModelPolicy) || !adapter.ValidModel(r.WorkerModel) || verifyRoutes(res.Routes, r.WorkerModel, r.WorkerProtocol) != nil {
			return fmt.Errorf("%w: unverified remote worker model", recovery.ErrUnknown)
		}
		expected := assessWorker(t, r.Revision)
		for _, row := range res.Routes {
			if row.Turn != 1 || row.Reason != expected.Reason || row.Target != expected.Target || row.Kind != "worker" || row.Model != r.WorkerModel || row.Routed != r.WorkerModel || row.PolicyFingerprint != r.ModelPolicy {
				return fmt.Errorf("%w: remote worker routing policy mismatch", recovery.ErrUnknown)
			}
		}
	}
	if len(t.Write) == 0 {
		if res.GitRef != "" || res.Commit != "" || res.Hash != "" || len(res.Files) > 0 {
			return errors.New("unexpected output for read task")
		}
		return nil
	}
	remote := n.Fetch[r.Request.Project]
	if !safeID.MatchString(remote) || res.GitRef != candidateRef(r, a) || !hashRE.MatchString(res.Commit) {
		return errors.New("invalid candidate reference")
	}
	// Fetch objects without updating any refs in the project. The receipt's
	// exact commit, not a mutable local tracking reference, is the sole input.
	if err := fetchCandidate(ctx, r.Path, remote, a.ID, *res); err != nil {
		return err
	}
	head, e := verifyBase(ctx, r.Path, res.Commit)
	if e != nil || head != res.Commit || !confirmPublication(ctx, r.Path, remote, a.ID, *res) {
		return fmt.Errorf("%w: candidate not confirmed after fetch", recovery.ErrUnknown)
	}
	// Local refs/replace must not rewrite the parent or contents attested by the peer.
	parents, e := g(ctx, r.Path, "--no-replace-objects", "show", "--no-patch", "--format=%P", head)
	if e != nil || parents != r.Request.Base {
		return errors.New("candidate not based on run SHA")
	}
	b, e := git(ctx, r.Path, nil, "--no-replace-objects", "diff", "--ignore-submodules=none", "--no-ext-diff", "--no-textconv", "--no-renames", "--binary", "--full-index", r.Request.Base, head, "--")
	if e != nil || len(b) == 0 || digest(b) != res.Hash {
		return errors.New("candidate content mismatch")
	}
	names, e := git(ctx, r.Path, nil, "--no-replace-objects", "diff", "--ignore-submodules=none", "--name-only", "--no-renames", "-z", r.Request.Base, head, "--")
	if e != nil {
		return e
	}
	var files []string
	for _, f := range strings.Split(string(names), "\x00") {
		if f == "" {
			continue
		}
		if !plan.ValidPath(f) || !plan.Within(f, t.Write) {
			return errors.New("remote candidate outside scope")
		}
		files = append(files, f)
	}
	if len(files) == 0 || !slices.Equal(files, res.Files) {
		return errors.New("candidate file list mismatch")
	}
	patch := filepath.Join(attemptDir(r, a), "candidate.patch")
	if err := atomicFile(patch, b); err != nil {
		return err
	}
	res.Patch = patch
	return nil
}
