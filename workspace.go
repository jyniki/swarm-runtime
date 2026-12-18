package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"swarm/internal/plan"
)

func origin(ctx context.Context, repo string) string {
	raw, e := g(ctx, repo, "remote", "get-url", "origin")
	if e != nil {
		return ""
	}
	if !strings.Contains(raw, "://") && regexp.MustCompile(`^(?:[^/@]+@)?[^/:]+:`).MatchString(raw) {
		raw = "ssh://" + strings.Replace(raw, ":", "/", 1)
	}
	u, e := url.Parse(raw)
	if e != nil || u.Hostname() == "" {
		return ""
	}
	return digest([]byte(strings.ToLower(u.Host) + "/" + strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git")))
}
func resolve(ctx context.Context, c Config, name string) (string, error) {
	if !safeID.MatchString(name) {
		return "", errors.New("invalid project name")
	}
	list := []string{}
	if p, ok := c.Projects[name]; ok {
		list = append(list, expand(p))
	} else {
		for _, root := range c.Roots {
			list = append(list, filepath.Join(expand(root), name))
		}
	}
	var repo string
	for _, p := range list {
		if !filepath.IsAbs(p) {
			return "", errors.New("expected absolute project path")
		}
		real, e := filepath.EvalSymlinks(p)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return "", e
		}
		top, e := g(ctx, real, "rev-parse", "--show-toplevel")
		if e != nil || top != real {
			return "", fmt.Errorf("%s is not a Git root", p)
		}
		if repo != "" && repo != real {
			return "", errors.New("ambiguous local checkout")
		}
		repo = real
	}
	if repo == "" {
		return "", errors.New("no matching checkout in configured projects/roots")
	}
	return repo, nil
}
func verifyBase(ctx context.Context, path, base string) (string, error) {
	if base == "" {
		base = "HEAD"
	} else if !hashRE.MatchString(base) {
		return "", errors.New("full SHA required")
	}
	return g(ctx, path, "rev-parse", "--verify", base+"^{commit}")
}
func runDir(id string) string              { return filepath.Join(home(), "runs", id) }
func attemptDir(r *Run, a *Attempt) string { return filepath.Join(runDir(r.ID), a.ID) }
func artifacts(r *Run) []*Attempt {
	var list []*Attempt
	for _, t := range r.Tasks {
		if t.Candidate != "" && r.Selections[t.Candidate] != t.ID {
			continue
		}
		if a := r.latest(t.ID); a != nil && a.Status == "done" {
			list = append(list, a)
		}
	}
	return list
}

// Replay each selected ancestor once, in dependency order, not completion order.
func patches(r *Run, t Task, all bool) ([]*Attempt, error) {
	seen := map[string]bool{}
	var list []*Attempt
	var visit func(string) error
	visit = func(k string) error {
		if seen[k] {
			return nil
		}
		seen[k] = true
		a := r.latest(k)
		if a == nil || a.Status != "done" {
			return fmt.Errorf("dependency %s has no accepted result", k)
		}
		for _, d := range r.task(k).Depends {
			if e := visit(d); e != nil {
				return e
			}
		}
		if a.Result.Patch != "" {
			list = append(list, a)
		}
		return nil
	}
	if all {
		for _, a := range artifacts(r) {
			if e := visit(a.Task); e != nil {
				return nil, e
			}
		}
	} else {
		for _, k := range t.Depends {
			if e := visit(k); e != nil {
				return nil, e
			}
		}
	}
	return list, nil
}
func applyInputs(ctx context.Context, r *Run, t Task, dir string, all bool) error {
	ps, e := patches(r, t, all)
	if e != nil {
		return e
	}
	for _, a := range ps {
		b, e := os.ReadFile(a.Result.Patch)
		if e != nil || digest(b) != a.Result.Hash {
			return errors.New("missing or corrupt candidate: " + a.Task)
		}
		if _, e = git(ctx, dir, b, "apply", "--index", "--binary", "--whitespace=nowarn", "-"); e != nil {
			return fmt.Errorf("conflict applying %s: %w", a.Task, e)
		}
	}
	return nil
}

// Git scans sibling worktree metadata while registering and removing a
// checkout. Serialize only those mutations, including across node processes
// sharing this runtime. Workers use their own indexes and run concurrently.
func changeWorktrees(ctx context.Context, repo string, args ...string) error {
	common, err := g(ctx, repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	common, err = filepath.EvalSymlinks(common)
	if err != nil {
		return err
	}
	unlock, err := lockFile(ctx, filepath.Join(home(), "worktrees-"+digest([]byte(common))+".lock"))
	if err != nil {
		return err
	}
	defer unlock()
	_, err = g(ctx, repo, append([]string{"worktree"}, args...)...)
	return err
}

func worktree(ctx context.Context, c Config, r *Run, a *Attempt) (string, error) {
	target := filepath.Join(expand(c.Worktrees), "swarm-"+a.ID, r.Request.Project)
	if !filepath.IsAbs(target) {
		return "", errors.New("worktrees path must be absolute")
	}
	if e := os.MkdirAll(filepath.Dir(target), 0700); e != nil {
		return "", e
	}
	e := changeWorktrees(ctx, r.Path, "add", "--detach", target, r.Request.Base)
	return target, e
}
func removeWT(r *Run, path string) error {
	clean, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	e := changeWorktrees(clean, r.Path, "remove", "--force", path)
	if e == nil {
		_ = os.Remove(filepath.Dir(path))
	}
	return e
}
func cleanTree(dir string) error {
	return filepath.WalkDir(dir, func(p string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if p == dir {
			return nil
		}
		if strings.EqualFold(d.Name(), ".git") {
			if p != filepath.Join(dir, ".git") {
				return errors.New("nested git metadata")
			}
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			ln, err := os.Readlink(p)
			if err != nil {
				return err
			}
			v, err := filepath.Rel(dir, filepath.Join(filepath.Dir(p), ln))
			if err != nil || filepath.IsAbs(ln) || !filepath.IsLocal(v) || strings.Contains("/"+strings.ToLower(v)+"/", "/.git/") {
				return fmt.Errorf("external or metadata symlink rejected: %s", p)
			}
		} else if !d.IsDir() && !d.Type().IsRegular() {
			return errors.New("unsupported special file")
		}
		return nil
	})
}

// No following directory symlinks or copying .git into LayerFS.
func copyTree(src, dst string) error {
	if e := cleanTree(src); e != nil {
		return e
	}
	return filepath.WalkDir(src, func(p string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if p == src {
			return nil
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, e := filepath.Rel(src, p)
		if e != nil {
			return e
		}
		q := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.Mkdir(q, 0700)
		}
		if d.Type()&os.ModeSymlink != 0 {
			v, e := os.Readlink(p)
			if e != nil {
				return e
			}
			return os.Symlink(v, q)
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		in, e := os.Open(p)
		if e != nil {
			return e
		}
		defer in.Close()
		out, e := os.OpenFile(q, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if e != nil {
			return e
		}
		_, e = io.Copy(out, in)
		ce := out.Close()
		return errors.Join(e, ce)
	})
}
func diff(ctx context.Context, path, tree string, allowed []string) (Result, []byte, error) {
	var res Result
	if e := cleanTree(path); e != nil {
		return res, nil, e
	}
	if _, e := g(ctx, path, "add", "-A", "--", "."); e != nil {
		return res, nil, e
	}
	names, e := git(ctx, path, nil, "diff", "--cached", "--no-renames", "--name-only", "-z", tree, "--")
	if e != nil {
		return res, nil, e
	}
	for _, p := range strings.Split(string(names), "\x00") {
		if p == "" {
			continue
		}
		if !plan.ValidPath(p) || !plan.Within(p, allowed) {
			return res, nil, fmt.Errorf("write outside task scope: %q", p)
		}
		res.Files = append(res.Files, p)
	}
	patch, e := git(ctx, path, nil, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--cached", "--binary", "--full-index", tree, "--")
	if e != nil {
		return res, nil, e
	}
	if len(patch) > 0 {
		res.Hash = digest(patch)
	}
	return res, patch, nil
}
func checkProject(ctx context.Context, c Config, r *Run) error {
	root, e := resolve(ctx, c, r.Request.Project)
	if e != nil {
		return e
	}
	if root != r.Path || origin(ctx, root) != r.Origin {
		return errors.New("project identity changed")
	}
	_, e = verifyBase(ctx, root, r.Request.Base)
	return e
}
func integrate(ctx context.Context, c Config, r *Run, a *Attempt) (ret Result, err error) {
	if err = checkProject(ctx, c, r); err != nil {
		return
	}
	dir, e := worktree(ctx, c, r, a)
	if e != nil {
		return ret, e
	}
	ret.Path = dir
	ret.Engine = "git"
	if e = applyInputs(ctx, r, Task{}, dir, true); e != nil {
		return ret, e
	}
	var allow []string
	for _, x := range artifacts(r) {
		allow = append(allow, x.Result.Files...)
	}
	summary, b, e := diff(ctx, dir, r.Request.Base, allow)
	if e != nil {
		return ret, e
	}
	ret.Hash = summary.Hash
	ret.Files = summary.Files
	if len(b) > 0 {
		ret.Patch = filepath.Join(attemptDir(r, a), "review.patch")
		if e = atomicFile(ret.Patch, b); e != nil {
			return ret, e
		}
	}
	for _, key := range r.Request.Checks {
		cmd := c.Checks[key]
		if len(cmd) == 0 {
			return ret, errors.New("missing approved check: " + key)
		}
		out, e := execute(ctx, dir, baseEnv(), nil, cmd...)
		ret.Text += key + ": " + trim(string(out), 2048) + "\n"
		if e != nil {
			return ret, fmt.Errorf("check %s failed: %w", key, e)
		}
	}
	changed, e := g(ctx, dir, "rev-parse", "HEAD")
	if e != nil || changed != r.Request.Base {
		return ret, errors.New("HEAD changed during verification")
	}
	after, final, e := diff(ctx, dir, r.Request.Base, allow)
	if e != nil || !slices.Equal(summary.Files, after.Files) || digest(b) != digest(final) {
		return ret, errors.New("checks mutated tracked output or produced unapproved files")
	}
	ret.Passed = true
	return ret, nil
}

// The review may be long. Refuse approval if a human or a background process
// edited the checkout since integration checks ran. Never stage the new edits.
func verifyDelivery(ctx context.Context, r *Run) error {
	x := r.latest("@integration")
	if x == nil || x.Status != "done" || !x.Result.Passed || r.Delivery == "" || r.Delivery != x.Result.Path {
		return errors.New("no verified integration")
	}
	dir := r.Delivery
	head, e := g(ctx, dir, "rev-parse", "HEAD")
	if e != nil || head != r.Request.Base {
		return errors.New("delivery checkout missing or HEAD changed")
	}
	dirty, e := g(ctx, dir, "diff", "--no-ext-diff", "--name-only", "--")
	if e != nil || dirty != "" {
		return errors.New("delivery has unstaged changes")
	}
	unknown, e := g(ctx, dir, "ls-files", "--others", "--exclude-standard")
	if e != nil || unknown != "" {
		return errors.New("delivery has unverified new files")
	}
	b, e := git(ctx, dir, nil, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--cached", "--binary", "--full-index", r.Request.Base, "--")
	if e != nil || len(b) == 0 && x.Result.Hash != "" || len(b) > 0 && digest(b) != x.Result.Hash {
		return errors.New("integrated patch changed after verification")
	}
	return nil
}
