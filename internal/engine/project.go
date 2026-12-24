package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Prefer explicit project registrations. Otherwise inspect only the immediate
// entries of the configured roots; a link's basename can differ from its target.
// Never pick between aliases that could carry different project checks.
func currentProject(ctx context.Context, c Config, dir string) (string, string, error) {
	root, err := g(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", err
	}
	matches := map[string]bool{}
	add := func(name, path string) {
		if !safeID.MatchString(name) {
			return
		}
		if real, err := filepath.EvalSymlinks(path); err == nil && real == root {
			matches[name] = true
		}
	}
	for name, path := range c.Projects {
		add(name, expand(path))
	}
	if len(matches) == 0 {
		for _, base := range c.Roots {
			base = expand(base)
			if !filepath.IsAbs(base) {
				return "", "", errors.New("expected absolute projects root")
			}
			entries, e := os.ReadDir(base)
			if os.IsNotExist(e) {
				continue
			}
			if e != nil {
				return "", "", e
			}
			for _, entry := range entries {
				name := entry.Name()
				if _, explicit := c.Projects[name]; explicit {
					continue
				}
				if name == filepath.Base(root) || entry.Type()&os.ModeSymlink != 0 {
					add(name, filepath.Join(base, name))
				}
			}
		}
	}
	if len(matches) == 0 {
		return "", "", errors.New("current checkout does not match a registered project")
	}
	if len(matches) > 1 {
		return "", "", errors.New("multiple aliases for current checkout; specify --project")
	}
	var name string
	for alias := range matches {
		name = alias
	}
	real, err := resolve(ctx, c, name)
	if err != nil {
		return "", "", err
	}
	if real != root {
		return "", "", errors.New("project target changed during lookup")
	}
	return name, root, nil
}

func project(ctx context.Context, c Config, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	if args[0] == "discover" && len(args) == 1 {
		return discoverProjects(ctx, c)
	}
	if args[0] == "list" {
		printJSON(c.Projects)
		return nil
	}
	if args[0] == "current" && len(args) == 1 {
		name, path, err := currentProject(ctx, c, ".")
		if err != nil {
			return err
		}
		return printProject(ctx, name, path)
	}
	if len(args) < 2 {
		return errors.New(usage)
	}
	name := args[1]
	if args[0] == "add" && len(args) == 3 {
		if args[2] == "" {
			return errors.New("expected a nonempty project path")
		}
		unlock, err := lockFile(ctx, filepath.Join(home(), "init.lock"))
		if err != nil {
			return err
		}
		defer unlock()
		// Re-read after acquiring the config writer lock. A concurrent registration
		// may already have saved another project since the CLI read its settings.
		c, err = config()
		if err != nil {
			return err
		}
		p, e := filepath.Abs(expand(args[2]))
		if e != nil {
			return e
		}
		if c.Projects == nil {
			c.Projects = map[string]string{}
		}
		if old := c.Projects[name]; old != "" && old != p {
			return errors.New("refusing to replace registered checkout")
		}
		c.Projects[name] = p
		path, sha, e := validateRegistration(ctx, c, name)
		if e != nil {
			return e
		}
		b, _ := json.MarshalIndent(c, "", "  ")
		if e = atomicFile(filepath.Join(home(), "config.json"), b); e != nil {
			return e
		}
		fmt.Fprintln(os.Stderr, "restart swarmd to reload config")
		reportProject(ctx, name, path, sha)
		return nil
	}
	if args[0] != "resolve" || len(args) != 2 {
		return errors.New(usage)
	}
	path, e := resolve(ctx, c, name)
	if e != nil {
		return e
	}
	return printProject(ctx, name, path)
}
func printProject(ctx context.Context, name, path string) error {
	sha, e := verifyBase(ctx, path, "")
	if e != nil {
		return e
	}
	reportProject(ctx, name, path, sha)
	return nil
}

func reportProject(ctx context.Context, name, path, sha string) {
	printJSON(map[string]string{"project": name, "root": path, "origin": origin(ctx, path), "head": sha})
}

func instanceAncestor(path string) (string, string, error) {
	for {
		_, err := os.Lstat(path)
		if err == nil {
			real, err := filepath.EvalSymlinks(path)
			return path, real, err
		}
		if !os.IsNotExist(err) || path == filepath.Dir(path) {
			return "", "", err
		}
		path = filepath.Dir(path)
	}
}

func outsideProject(path, root string) bool {
	project, err := os.Stat(root)
	if err != nil {
		return false
	}
	for p := path; ; p = filepath.Dir(p) {
		if info, err := os.Stat(p); err != nil || !info.IsDir() || os.SameFile(project, info) {
			return false
		}
		if p == filepath.Dir(p) {
			return true
		}
	}
}

func validateRegistration(ctx context.Context, c Config, name string) (string, string, error) {
	root, err := resolve(ctx, c, name)
	if err != nil {
		return "", "", err
	}
	_, real, err := instanceAncestor(home())
	if err != nil || !outsideProject(real, root) {
		return "", "", errors.New("use a SWARM_HOME directory outside the project")
	}
	sha, err := verifyBase(ctx, root, "")
	if err != nil || !hashRE.MatchString(sha) {
		return "", "", errors.New("project requires a committed HEAD; verify the checkout or create its first commit before registration")
	}
	return root, sha, nil
}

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

// Only inspect immediate entries of explicitly configured roots. Discovery does
// not register projects or grant access, even for an unambiguous match.
func discoverProjects(ctx context.Context, c Config) error {
	names := map[string]bool{}
	for name := range c.Projects {
		names[name] = true
	}
	for _, raw := range c.Roots {
		root := expand(raw)
		if !filepath.IsAbs(root) {
			return errors.New("expected absolute projects root")
		}
		entries, e := os.ReadDir(root)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return e
		}
		for _, entry := range entries {
			if (entry.IsDir() || entry.Type()&os.ModeSymlink != 0) && safeID.MatchString(entry.Name()) {
				names[entry.Name()] = true
			}
		}
	}
	ids := make([]string, 0, len(names))
	for name := range names {
		ids = append(ids, name)
	}
	sort.Strings(ids)
	rows := []object{}
	for _, name := range ids {
		if e := ctx.Err(); e != nil {
			return e
		}
		_, registered := c.Projects[name]
		row := object{"project": name, "registered": registered}
		root, e := resolve(ctx, c, name)
		if e == nil {
			var base string
			base, e = verifyBase(ctx, root, "")
			if e == nil {
				row["root"] = root
				row["head"] = base
				row["origin"] = origin(ctx, root)
			}
		}
		if e != nil {
			row["diagnostic"] = e.Error()
		}
		rows = append(rows, row)
	}
	printJSON(rows)
	return nil
}
