package engine

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jyniki/swarm-runtime/internal/auth"
	"github.com/jyniki/swarm-runtime/internal/store"
)

func initConfig(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	p := fs.String("project", "", "Git root")
	name := fs.String("name", "", "name")
	if e := fs.Parse(args); e != nil {
		return e
	}
	if fs.NArg() != 0 {
		return errors.New(usage)
	}
	c := defaults()
	if fs.NFlag() != 0 {
		if *p == "" {
			return errors.New("expected a nonempty --project path; omit both flags for an empty instance")
		}
		abs, err := filepath.Abs(expand(*p))
		if err != nil {
			return err
		}
		if *name == "" {
			*name = filepath.Base(abs)
		}
		c.Projects[*name] = abs
		if _, _, err := validateRegistration(ctx, c, *name); err != nil {
			return err
		}
	}
	if e := os.MkdirAll(home(), 0700); e != nil {
		return e
	}
	if info, err := os.Lstat(home()); err != nil || !info.IsDir() {
		return errors.New("invalid instance directory")
	}
	if entries, err := os.ReadDir(home()); err != nil || len(entries) != 0 {
		return errors.New("init requires an empty instance directory")
	}
	lock, e := os.OpenFile(filepath.Join(home(), "init.lock"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if e != nil {
		return e
	}
	defer lock.Close()
	if e := writeInitialConfig(c); e != nil {
		return e
	}
	fmt.Println(filepath.Join(home(), "config.json"))
	return nil
}
func writeInitialConfig(c Config) error {
	cfg := filepath.Join(home(), "config.json")
	if _, e := os.Lstat(cfg); !os.IsNotExist(e) {
		return errors.New("config already exists; use project add")
	}
	token := uid() + uid()
	c.Format = Protocol
	c.Instance = auth.Instance(token)
	if e := atomicFile(tokenFile(), []byte(token)); e != nil {
		return e
	}
	if e := atomicFile(ownerPath(), jsonBytes(coordinatorOwner{Protocol: Protocol, Instance: c.Instance, Owner: "local", Generation: 1})); e != nil {
		return e
	}
	if e := store.Init(home(), c.Instance); e != nil {
		return e
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return atomicFile(cfg, b)
}
