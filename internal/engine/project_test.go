package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCurrentProjectAliases(t *testing.T) {
	c, repo := fixture(t)
	nested := filepath.Join(repo, "src")
	must(t, os.Mkdir(nested, 0700))
	links := t.TempDir()
	c.Roots = []string{links}
	link := func(name, path string) { must(t, os.Symlink(path, filepath.Join(links, name))) }
	link("demo-repo", repo)
	link("missing", filepath.Join(links, "absent"))
	check := func(name, reason string) {
		t.Helper()
		actual, root, err := currentProject(context.Background(), c, nested)
		if reason != "" {
			if err == nil || !strings.Contains(err.Error(), reason) {
				t.Fatalf("project=%q expected %s, got %v", actual, reason, err)
			}
			return
		}
		must(t, err)
		if actual != name || root != repo {
			t.Fatal(actual, root)
		}
	}
	check("sample", "") // explicit registrations override the link farm
	c.Projects["second"] = repo
	check("", "multiple aliases")
	clear(c.Projects)
	check("demo-repo", "")
	link("second", repo)
	check("", "multiple aliases")
	c.Projects["second"] = filepath.Join(links, "absent")
	check("demo-repo", "")
	c.Projects["demo-repo"] = filepath.Join(links, "absent")
	check("", "does not match")
}
