package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const usage = `Swarm Runtime
  swarm acp --demo | swarm acp --project NAME --allow-runs
  swarmctl evidence RUN_ID
  swarmctl maintenance [preview|leases|doctor] [--run ID]
  swarmctl init [--project /absolute/path] [--name NAME] [--routing FILE]
  swarmctl project add NAME /absolute/path | project list | project resolve NAME
  swarmctl doctor | nodes | serve | health | version
  swarmctl run --project NAME [--mode auto|local|remote|hybrid] [--commander codex|claude-code] [--checks name,...] [--key KEY] GOAL
  swarmctl submit FILE.json [--key KEY]  (or submit -)
  swarmctl list [source reference] | inspect ID | wait ID [seconds] | events ID [after] | artifacts ID
  swarmctl pause|resume|cancel ID [--key KEY]
  swarmctl message|approve|retry|select|switch ID VALUE [--key KEY]
  swarmctl bind ID SOURCE REFERENCE | reconcile ID ATTEMPT confirmed-inactive
  swarmctl recover ID ATTEMPT | swarmctl mcp | swarmctl route-check
  swarmctl demo-mcp orca|multica ENVIRONMENT
  swarmctl demo-session SOURCE ENVIRONMENT CONVERSATION start|new|status|history|use|attach|cancel [RUN_ID|CURSOR|EVENT_ID] [EVENT_ID]
  SWARM_HOME controls configuration/state. SWARM_ADDR=127.0.0.1:8741`

func initConfig(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	policy := fs.String("routing", "", "isolated routing policy file")
	p := fs.String("project", "", "Git root")
	name := fs.String("name", "", "name")
	if e := fs.Parse(args); e != nil {
		return e
	}
	if fs.NArg() != 0 {
		return errors.New(usage)
	}
	if e := os.MkdirAll(home(), 0700); e != nil {
		return e
	}
	unlock, e := lockFile(context.Background(), filepath.Join(home(), "init.lock"))
	if e != nil {
		return e
	}
	defer unlock()
	c := defaults()
	if *policy != "" {
		b, e := os.ReadFile(*policy)
		if e != nil {
			return e
		}
		if e = decode(b, &c.Policy); e != nil {
			return e
		}
	}
	if *p != "" {
		abs, e := filepath.Abs(expand(*p))
		if e != nil {
			return e
		}
		if *name == "" {
			*name = filepath.Base(abs)
		}
		c.Projects[*name] = abs
		if _, e := resolve(context.Background(), c, *name); e != nil {
			return e
		}
	}
	cfg := filepath.Join(home(), "config.json")
	if _, e := os.Lstat(cfg); !os.IsNotExist(e) {
		return errors.New("config already exists; use project add")
	}
	if _, e := os.Lstat(tokenFile()); os.IsNotExist(e) {
		if e = atomicFile(tokenFile(), []byte(uid()+uid())); e != nil {
			return e
		}
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	if e := atomicFile(cfg, b); e != nil {
		return e
	}
	fmt.Println(cfg)
	return nil
}
func serve(ctx context.Context, c Config) error {
	tok, e := os.ReadFile(tokenFile())
	if e != nil {
		return e
	}
	token := strings.TrimSpace(string(tok))
	if len(token) < 32 || !strings.HasPrefix(address(), "127.0.0.1:") {
		return errors.New("invalid local token or bind address")
	}
	ln, e := net.Listen("tcp4", address())
	if e != nil {
		return e
	}
	defer ln.Close()
	cleanup, err := startPolicy(ctx, &c)
	if err != nil {
		return err
	}
	defer cleanup()
	en, e := engine(c)
	if e != nil {
		return e
	}
	defer en.store.close()
	sub, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() { en.loop(sub); close(done) }()
	srv := &http.Server{Handler: en.api(token), ReadHeaderTimeout: 6 * time.Second, ReadTimeout: 20 * time.Second, IdleTimeout: 30 * time.Second, BaseContext: func(net.Listener) context.Context { return sub }}
	exit := make(chan error, 1)
	go func() { exit <- srv.Serve(ln) }()
	fmt.Fprintln(os.Stderr, "swarmd", Version, "listening", ln.Addr())
	select {
	case <-ctx.Done():
	case e = <-exit:
	}
	cancel()
	srv.Close()
	<-done
	return e
}
func printJSON(x any) { b, _ := json.MarshalIndent(x, "", "  "); fmt.Println(string(b)) }
func doctor(ctx context.Context, c Config) map[string]any {
	data := map[string]any{"version": Version, "home": home(), "group": c.Group}
	for _, bin := range []string{"git", "layerfs", "codex", "claude", "jcode", "magpie", "ssh", "orca", "t3", "multica"} {
		p, _ := exec.LookPath(bin)
		data[bin] = p
	}
	found := false
	if gateway(c) == nil {
		cl := http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		req, _ := http.NewRequestWithContext(ctx, "GET", strings.TrimSuffix(c.Magpie, "/")+"/models", nil)
		if v := os.Getenv("SWARM_MAGPIE_KEY"); v != "" {
			req.Header.Set("Authorization", "Bearer "+v)
		}
		if res, e := cl.Do(req); e == nil {
			defer res.Body.Close()
			var models struct{ Data []struct{ ID string } }
			if json.NewDecoder(res.Body).Decode(&models) == nil {
				for _, m := range models.Data {
					found = found || m.ID == c.Group
				}
			}
		}
	}
	data["route_available"] = found
	data["nodes"] = c.Nodes
	return data
}
func current(ctx context.Context, id string) (Run, error) {
	var r Run
	if !safeID.MatchString(id) {
		return r, errors.New("invalid id")
	}
	b, e := call(ctx, "runs/"+id, nil, "")
	if e == nil {
		e = json.Unmarshal(b, &r)
	}
	return r, e
}
func sendCommand(ctx context.Context, id string, cmd Command, key string) ([]byte, error) {
	r, e := current(ctx, id)
	if e != nil {
		return nil, e
	}
	if cmd.Epoch == 0 {
		cmd.Epoch = r.Epoch
	}
	if cmd.Revision == 0 {
		cmd.Revision = r.Revision
	}
	return call(ctx, "runs/"+id+"/commands", cmd, key)
}
func project(ctx context.Context, c Config, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	if args[0] == "list" {
		printJSON(c.Projects)
		return nil
	}
	if len(args) < 2 {
		return errors.New(usage)
	}
	name := args[1]
	if args[0] == "add" && len(args) == 3 {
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
		if _, e = resolve(ctx, c, name); e != nil {
			return e
		}
		b, _ := json.MarshalIndent(c, "", "  ")
		if e = atomicFile(filepath.Join(home(), "config.json"), b); e != nil {
			return e
		}
		fmt.Fprintln(os.Stderr, "restart swarmd to reload config")
	} else if args[0] != "resolve" {
		return errors.New(usage)
	}
	path, e := resolve(ctx, c, name)
	if e != nil {
		return e
	}
	sha, e := verifyBase(ctx, path, "")
	if e != nil {
		return e
	}
	printJSON(map[string]string{"project": name, "root": path, "origin": origin(ctx, path), "head": sha})
	return nil
}
func runCLI(ctx context.Context, args []string) error {
	if len(args) == 0 || one(args[0], "help", "--help", "-h") {
		fmt.Println(usage)
		return nil
	}
	op := args[0]
	args = args[1:]
	if one(op, "version", "--version") {
		fmt.Println(Version)
		return nil
	}
	if one(op, "demo-session", "demo-mcp") {
		return demoCLI(ctx, append([]string{op}, args...))
	}
	if op == "evidence" {
		return evidenceCLI(ctx, args)
	}
	if op == "maintenance" {
		return maintenance(ctx, args)
	}
	if op == "acp" {
		return acp(ctx, args)
	}
	if op == "init" {
		return initConfig(args)
	}
	if op == "mcp" {
		return mcp(ctx)
	}
	if one(op, "serve", "doctor", "route-check", "project", "nodes", "node-exec", "node-receipt") {
		c, e := config()
		if e != nil {
			return e
		}
		switch op {
		case "serve":
			return serve(ctx, c)
		case "doctor", "route-check":
			if op == "route-check" {
				cleanup, err := startPolicy(ctx, &c)
				if err != nil {
					return err
				}
				defer cleanup()
			}
			data := doctor(ctx, c)
			printJSON(data)
			if op == "route-check" && data["route_available"] != true {
				return errors.New("missing Magpie route")
			}
			return nil
		case "nodes":
			printJSON(c.Nodes)
			return nil
		case "project":
			return project(ctx, c, args)
		default:
			b, e := io.ReadAll(io.LimitReader(os.Stdin, MaxPayload))
			if e != nil {
				return e
			}
			rec, e := node(ctx, c, b, op == "node-receipt")
			if e != nil {
				return e
			}
			printJSON(rec)
			return nil
		}
	}
	key := uid()
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--key" {
			key = args[i+1]
			args = append(args[:i], args[i+2:]...)
			break
		}
	}
	var b []byte
	var e error
	switch op {
	case "health":
		b, e = call(ctx, "health", nil, "")
	case "submit", "run":
		var q Request
		if op == "submit" {
			if len(args) != 1 {
				return errors.New(usage)
			}
			var data []byte
			if args[0] == "-" {
				data, e = io.ReadAll(io.LimitReader(os.Stdin, MaxPayload+1))
			} else {
				data, e = os.ReadFile(args[0])
			}
			if e != nil {
				return e
			}
			if e = decode(data, &q); e != nil {
				return e
			}
		} else {
			fs := flag.NewFlagSet("run", flag.ContinueOnError)
			fs.StringVar(&q.Project, "project", "", "project")
			fs.StringVar(&q.Commander, "commander", "", "planner")
			fs.StringVar(&q.Source, "source", "cli", "workbench")
			fs.StringVar(&q.Reference, "ref", "", "external reference")
			fs.StringVar(&q.Base, "base", "", "baseline SHA")
			fs.StringVar(&q.Acceptance, "acceptance", "", "constraints")
			fs.StringVar(&q.Mode, "mode", "auto", "mode")
			checks := fs.String("checks", "", "verification commands")
			if e = fs.Parse(args); e != nil {
				return e
			}
			q.Goal = strings.Join(fs.Args(), " ")
			if *checks != "" {
				q.Checks = strings.Split(*checks, ",")
			}
			if q.Project == "" {
				root, err := g(ctx, ".", "rev-parse", "--show-toplevel")
				if err != nil {
					return err
				}
				q.Project = filepath.Base(root)
				if c, err := config(); err == nil {
					for name, p := range c.Projects {
						real, _ := filepath.EvalSymlinks(expand(p))
						if real == root {
							q.Project = name
						}
					}
					real, err := resolve(ctx, c, q.Project)
					if err != nil || real != root {
						return errors.New("current checkout does not match registered project")
					}
				}
				q.Base, e = verifyBase(ctx, root, q.Base)
				if e != nil {
					return e
				}
			}
		}
		b, e = call(ctx, "runs", q, key)
	case "list":
		path := "runs"
		if len(args) == 2 {
			path += "?source=" + url.QueryEscape(args[0]) + "&ref=" + url.QueryEscape(args[1])
		}
		b, e = call(ctx, path, nil, "")
	default:
		if len(args) == 0 || !safeID.MatchString(args[0]) {
			return errors.New(usage)
		}
		id := args[0]
		args = args[1:]
		path := "runs/" + id
		switch op {
		case "inspect", "status":
			b, e = call(ctx, path, nil, "")
		case "events", "artifacts":
			path += "/" + op
			if len(args) > 0 {
				path += "?after=" + url.QueryEscape(args[0])
			}
			b, e = call(ctx, path, nil, "")
		case "wait":
			seconds := 600
			if len(args) > 0 {
				if _, e = fmt.Sscan(args[0], &seconds); e != nil {
					return e
				}
			}
			until := time.Now().Add(time.Duration(seconds) * time.Second)
			for {
				r, err := current(ctx, id)
				if err != nil {
					return err
				}
				if one(r.State, "blocked", "paused", "ready", "cancelled", "choosing", "awaiting_review") && !r.working() {
					printJSON(r)
					if r.State == "blocked" || r.State == "cancelled" {
						return errors.New(r.State + ": " + r.Reason)
					}
					return nil
				}
				if time.Now().After(until) {
					return errors.New("wait timeout; run continues")
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(350 * time.Millisecond):
				}
			}
		default:
			cmd := Command{Op: op, Value: strings.Join(args, " ")}
			if op == "bind" || op == "reconcile" {
				if len(args) != 2 {
					return errors.New(usage)
				}
				if op == "bind" {
					cmd.Source = args[0]
					cmd.Reference = args[1]
					cmd.Value = ""
				} else {
					cmd.Task = args[0]
					cmd.Value = args[1]
				}
			}
			if op == "retry" || op == "recover" {
				cmd.Task = cmd.Value
				cmd.Value = ""
			}
			b, e = sendCommand(ctx, id, cmd, key)
		}
	}
	if e != nil {
		return e
	}
	_, e = os.Stdout.Write(b)
	return e
}
func main() {
	syscall.Umask(0077)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	args := os.Args[1:]
	if len(args) == 0 {
		switch filepath.Base(os.Args[0]) {
		case "swarmd":
			args = []string{"serve"}
		case "swarm-mcp":
			args = []string{"mcp"}
		}
	}
	if e := runCLI(ctx, args); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
