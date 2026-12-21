package workspace

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func CheckTree(dir string) error {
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
func CopyTree(src, dst string) error {
	if e := CheckTree(src); e != nil {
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
