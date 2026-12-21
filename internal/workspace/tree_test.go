package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProjectionExcludesGitAndFencesLinks(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for _, file := range []string{".git", "file"} {
		if err := os.WriteFile(filepath.Join(src, file), []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("file", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	if err := CopyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dst, ".git")); !os.IsNotExist(err) {
		t.Fatal("copied .git")
	}
	if v, err := os.Readlink(filepath.Join(dst, "link")); err != nil || v != "file" {
		t.Fatal(v, err)
	}
	for _, target := range []string{"../outside", ".git/config"} {
		tree := t.TempDir()
		if err := os.Symlink(target, filepath.Join(tree, "link")); err != nil {
			t.Fatal(err)
		}
		if err := CopyTree(tree, t.TempDir()); err == nil {
			t.Errorf("accepted %s", target)
		}
	}
}
