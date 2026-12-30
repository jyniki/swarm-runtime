package engine

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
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
	parent, real, err := instanceAncestor(path)
	if err != nil || real != parent || !outsideProject(real, root) {
		return "", bad
	}
	return path, nil
}

func studioSetup(ctx context.Context, args []string) error {
	return studioSetupOutput(ctx, args, os.Stdout)
}

func studioSetupOutput(ctx context.Context, args []string, output io.Writer) error {
	fs := flag.NewFlagSet("studio setup", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var providers studioProviderFlags
	providers.register(fs)
	project := fs.String("project", "", "Git root")
	name := fs.String("name", "", "project name")
	control := fs.Bool("control", false, "allow local execution")
	check := fs.String("check", "", "go-test or npm-test")
	confirm := fs.String("confirm", "", "exact preview fingerprint")
	if err := fs.Parse(args); err != nil {
		return errors.New("invalid studio setup arguments; provide --providers FILE or both provider URLs, models and protocols")
	}
	checks := map[string][]string{"go-test": goSuite, "npm-test": {"npm", "test"}}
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
	c.Providers, err = providers.resolve(root)
	if err != nil {
		return err
	}
	dir, err := newStudioHome(root)
	if err != nil {
		return err
	}
	c.Worktrees = filepath.Join(dir, "worktrees")
	base, err := verifyBase(probe, root, "")
	if err != nil || !hashRE.MatchString(base) {
		return errors.New("project requires a committed HEAD")
	}
	grant := Grant{Client: "studio", Project: *name, Root: root, Base: base, Origin: origin(probe, root), Control: *control}
	plan := object{"protocol": Protocol, "version": Version, "project": *name, "path": *project, "root": root, "home": dir, "address": address(), "base": base, "origin": grant.Origin, "control": *control, "check": *check, "command": checks[*check]}
	if providers.supplied() {
		plan["providers"] = c.Providers.Public()
		plan["provider_configuration_fingerprint"] = digest(jsonBytes(c.Providers))
	}
	pin := digest(jsonBytes(plan))
	if *confirm == "" {
		plan["fingerprint"] = pin
		return json.NewEncoder(output).Encode(plan)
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
	binding, _, err := studioBinding(c)
	if err != nil {
		return err
	}
	unlock()
	unlock = nil
	return serveStudio(ctx, c, ln, pin, binding)
}
