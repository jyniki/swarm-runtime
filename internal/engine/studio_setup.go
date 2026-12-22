package engine

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

func newStudioHome(root string) (string, error) {
	bad := errors.New("setup requires a new absolute SWARM_HOME outside the project")
	path := os.Getenv("SWARM_HOME")
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return "", bad
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return "", bad
	}
	parent := filepath.Dir(path)
	for {
		if info, err := os.Lstat(parent); err == nil {
			if !info.IsDir() {
				return "", bad
			}
			break
		} else if !os.IsNotExist(err) || parent == filepath.Dir(parent) {
			return "", bad
		}
		parent = filepath.Dir(parent)
	}
	real, err := filepath.EvalSymlinks(parent)
	if err != nil || real != parent {
		return "", bad
	}
	project, err := os.Stat(root)
	if err != nil {
		return "", bad
	}
	for p := parent; ; p = filepath.Dir(p) {
		if info, err := os.Stat(p); err != nil || os.SameFile(project, info) {
			return "", bad
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	return path, nil
}

func studioSetup(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("studio setup", flag.ContinueOnError)
	project := fs.String("project", "", "Git root")
	name := fs.String("name", "", "project name")
	control := fs.Bool("control", false, "allow local execution")
	check := fs.String("check", "", "go-test or npm-test")
	confirm := fs.String("confirm", "", "exact preview fingerprint")
	if err := fs.Parse(args); err != nil {
		return err
	}
	checks := map[string][]string{"go-test": {"go", "test", "./..."}, "npm-test": {"npm", "test"}}
	if fs.NArg() != 0 || !safeID.MatchString(*name) || !filepath.IsAbs(*project) || strings.IndexFunc(*project, unicode.IsControl) >= 0 || (*control && checks[*check] == nil) || (!*control && *check != "") {
		return errors.New("expected Git root, project name and optional --control --check go-test|npm-test")
	}
	addr, err := netip.ParseAddrPort(address())
	if err != nil || addr.Addr().String() != "127.0.0.1" || addr.String() != address() {
		return errors.New("setup requires a loopback address")
	}
	c := defaults()
	c.Roots = []string{}
	c.Projects[*name] = *project
	c.RequireChecks = true
	if *control {
		c.Checks[*check] = checks[*check]
		c.DefaultChecks = map[string][]string{*name: {*check}}
	}
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	root, err := resolve(probe, c, *name)
	if err != nil || strings.IndexFunc(root, unicode.IsControl) >= 0 {
		return errors.New("select a Git root")
	}
	dir, err := newStudioHome(root)
	if err != nil {
		return err
	}
	base, err := verifyBase(probe, root, "")
	if err != nil || !hashRE.MatchString(base) {
		return errors.New("project requires a committed HEAD")
	}
	grant := Grant{Client: "studio", Project: *name, Root: root, Base: base, Origin: origin(probe, root), Control: *control}
	plan := object{"protocol": Protocol, "version": Version, "project": *name, "path": *project, "root": root, "home": dir, "address": address(), "base": base, "origin": grant.Origin, "control": *control, "check": *check, "command": checks[*check]}
	pin := digest(jsonBytes(plan))
	if *confirm == "" {
		plan["fingerprint"] = pin
		return json.NewEncoder(os.Stdout).Encode(plan)
	}
	if *confirm != pin || !grant.valid(probe, c) {
		return errors.New("setup changed; review a new preview")
	}
	ln, err := net.Listen("tcp4", address())
	if err != nil {
		return err
	}
	defer ln.Close()
	if err = os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	unlock, err := lockFile(probe, filepath.Join(dir, "init.lock"))
	if err != nil {
		return err
	}
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	if err = writeInitialConfig(c); err != nil {
		return err
	}
	c, err = config()
	if err != nil {
		return err
	}
	if !grant.valid(probe, c) {
		return errors.New("project changed before authorization")
	}
	if err = saveGrant(c, grant, ln.Addr().String()); err != nil {
		return err
	}
	c, err = config()
	if err != nil {
		return err
	}
	claim, err := claimOwner(c, nil)
	if err != nil {
		return err
	}
	defer claim.release()
	unlock()
	unlock = nil
	return serveBound(ctx, c, claim.owner, ln, func() {
		_ = json.NewEncoder(os.Stdout).Encode(object{"protocol": Protocol, "instance": c.Instance, "fingerprint": pin, "address": ln.Addr().String()})
	})
}
