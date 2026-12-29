package engine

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
	"path/filepath"
	"strings"
	"time"

	"github.com/jyniki/swarm-runtime/internal/auth"
	"github.com/jyniki/swarm-runtime/internal/store"
	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

const usage = `Swarm Runtime
  swarm acp --demo | swarm acp --project NAME --allow-runs
  swarmctl orca-mcp --bot UUID --project NAME [--allow-runs | --check | --check-runtime]
  swarmctl studio|orca|multica grant PROJECT [--control]
  swarmctl studio grant PROJECT --control [--mode hybrid|remote] [--questions]
  swarmctl evidence RUN_ID [--summary]
  swarmctl calibrate [--controller-key-env NAME] [--worker-key-env NAME] controller|worker [--confirm]
  swarmctl maintenance [preview|leases|doctor] [--run ID]
  swarmctl studio list-models controller|worker BASE_URL
  swarmctl studio test-model controller|worker BASE_URL PROVIDER/MODEL PROTOCOL CLIENT_UUID --confirm
  swarmctl studio setup --project PATH --name NAME [--control --check go-test|npm-test] [--providers FILE | --controller-url URL --worker-url URL --controller-model ID --worker-model ID --controller-protocol responses --worker-protocol responses|chat/completions|messages] [--confirm FINGERPRINT]
  swarmctl studio restore|status|providers INSTANCE BINDING | studio stop|catalog INSTANCE BINDING BOOT_ID
  swarmctl studio test-controller|test-worker INSTANCE BINDING BOOT_ID CLIENT_UUID --confirm
  swarmctl init [--project /absolute/path [--name NAME]]
  swarmctl project add NAME /absolute/path | project list | project discover | project current | project resolve NAME
  swarmctl doctor | route-check [--controller-key-env NAME] [--worker-key-env NAME]
  swarmctl serve [--controller-key-env NAME] [--worker-key-env NAME] [OWNER GENERATION]
  NAME: OPENAI_API_KEY or DEEPSEEK_API_KEY for matching official services only
  swarmctl nodes | health | version
  swarmctl agent-status
  swarmctl coordinator status | coordinator transfer OWNER GENERATION NEW_OWNER
  swarmctl nodes [--controller-key-env NAME] [--worker-key-env NAME] check NODE PROJECT [--base SHA] [--models] [--write]
  swarmctl run --project NAME [--mode auto|local|remote|hybrid] [--autonomy L0..L4] [--scope paths] [--protected paths] [--goal-id ID] [--max-repairs N] [--checks name,...] [--key KEY] GOAL
  swarmctl submit FILE.json [--key KEY]  (or submit -)
  swarmctl list [source reference] | inspect ID | wait ID [seconds] | events ID [after] | artifacts ID
  swarmctl turns ID [after [through]] | receipt KEY
  swarmctl pause|resume|cancel ID [--key KEY]
  swarmctl message|approve|accept|retry|select ID VALUE [--key KEY]
  swarmctl retry-review ID ATTEMPT INTEGRATION_SHA256 [--key KEY]
  swarmctl decide ID DECISION_ID approve|reject [--key KEY]
  swarmctl bind ID SOURCE REFERENCE | reconcile ID ATTEMPT confirmed-inactive
  swarmctl recover ID ATTEMPT | swarmctl mcp | swarmctl route-check
  swarmctl demo-mcp orca|multica ENVIRONMENT
  swarmctl demo-session SOURCE ENVIRONMENT CONVERSATION start|new|status|history|use|attach|cancel [RUN_ID|CURSOR|EVENT_ID] [EVENT_ID]
  SWARM_HOME controls configuration/state. SWARM_ADDR=127.0.0.1:8741`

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
func serve(ctx context.Context, c Config, owner coordinatorOwner) error {
	if !strings.HasPrefix(address(), "127.0.0.1:") {
		return errors.New("invalid local bind address")
	}
	ln, e := net.Listen("tcp4", address())
	if e != nil {
		return e
	}
	defer ln.Close()
	return serveBound(ctx, c, owner, ln, uid(), nil)
}
func serveBound(ctx context.Context, c Config, owner coordinatorOwner, ln net.Listener, boot string, ready func(*Engine) func()) error {
	tok, e := os.ReadFile(tokenFile())
	if e != nil {
		return e
	}
	token := strings.TrimSpace(string(tok))
	if auth.Instance(token) != c.Instance || len(token) < 32 || !strings.HasPrefix(address(), "127.0.0.1:") {
		return errors.New("invalid local token or bind address")
	}
	en, e := engine(c)
	if e != nil {
		return e
	}
	defer en.store.close()
	en.coordinator = coordinatorBoot{Owner: owner.Owner, Generation: owner.Generation, BootID: boot}
	sub, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() { en.loop(sub); close(done) }()
	srv := &http.Server{Handler: en.api(token), ReadHeaderTimeout: 6 * time.Second, ReadTimeout: 20 * time.Second, IdleTimeout: 30 * time.Second, BaseContext: func(net.Listener) context.Context { return sub }}
	exit := make(chan error, 1)
	go func() { exit <- srv.Serve(ln) }()
	if ready != nil {
		defer ready(en)()
	}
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
func diagnosticCLI(ctx context.Context, op string, sources providerSources) error {
	data := map[string]any{"version": Version, "protocol": Protocol, "check": op, "ok": false}
	fail := func(code, message string) error {
		data["code"], data["error"] = code, message
		printJSON(data)
		return errors.New(message)
	}
	c, err := configWithSources(sources)
	if err != nil {
		var pathErr *os.PathError
		if errors.As(err, &pathErr) && pathErr.Path == filepath.Join(home(), "config.json") {
			if errors.Is(err, os.ErrNotExist) {
				return fail(protocol.CodeNotFound, "config.json missing; check SWARM_HOME or initialize an empty directory")
			}
			return fail(protocol.CodeUnavailable, "cannot read config.json; check file access")
		}
		return fail(protocol.CodeContractMismatch, "configuration or state rejected; check the current format, instance and adapter bindings")
	}
	data["home"], data["adapters"] = home(), c.bindings()

	required := map[string]bool{"git": true, "codex": true, "jcode": true, "layerfs": c.Workspace == "layerfs", "ssh": len(c.Nodes) > 0}
	checks := []map[string]any{}
	allBinaries := []string{"git", "layerfs", "codex", "claude", "jcode", "ssh", "orca", "t3", "multica"}
	var missing []string
	for _, bin := range allBinaries {
		path, err := exec.LookPath(bin)
		if err != nil {
			path = ""
		}
		data[bin] = path
		check := map[string]any{"name": bin, "required": required[bin], "available": path != ""}
		if path != "" {
			check["path"] = path
		}
		checks = append(checks, check)
		if required[bin] && path == "" {
			missing = append(missing, bin)
		}
	}
	status, probes, err := probeRoutes(ctx, c)
	data["route_checks"] = probes
	data["routing"] = status
	data["route_available"] = err == nil
	data["nodes"] = c.Nodes
	data["checks"] = checks
	if err != nil {
		data["route_error"] = err.Error()
		return fail(protocol.CodeUnavailable, "Native provider configuration failed: "+err.Error())
	}
	if op == "doctor" && len(missing) > 0 {
		return fail(protocol.CodeUnavailable, "required tools unavailable: "+strings.Join(missing, ", "))
	}
	data["ok"] = true
	printJSON(data)
	return nil
}
func current(ctx context.Context, id string) (Run, error) {
	r, _, err := readRunSnapshot(ctx, id)
	return r, err
}
func readRunSnapshot(ctx context.Context, id string) (Run, []byte, error) {
	var r Run
	if !safeID.MatchString(id) {
		return r, nil, errors.New("invalid id")
	}
	b, e := call(ctx, "runs/"+id, nil, "")
	if e == nil {
		e = json.Unmarshal(b, &r)
	}
	return r, b, e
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
func RunCLI(ctx context.Context, args []string) error {
	if len(args) == 0 || one(args[0], "help", "--help", "-h") {
		fmt.Println(usage)
		return nil
	}
	op := args[0]
	args = args[1:]
	if op == "agent-status" {
		if len(args) != 0 {
			return errors.New("agent-status takes no arguments")
		}
		return json.NewEncoder(os.Stdout).Encode(agentStatus(ctx))
	}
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
	if op == "studio" && len(args) > 0 && args[0] == "test-model" {
		receipt, err := draftInference(ctx, args[1:])
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(receipt)
	}
	if op == "studio" && len(args) > 0 && args[0] == "list-models" {
		receipt, err := discoverModels(ctx, args[1:])
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(receipt)
	}
	if op == "studio" && len(args) > 0 && args[0] == "setup" {
		return studioSetup(ctx, args[1:])
	}
	if op == "studio" && len(args) > 0 && one(args[0], "restore", "stop", "status", "providers", "catalog", "test-controller", "test-worker") {
		return studioServiceCLI(ctx, args)
	}
	if one(op, "studio", "multica", "orca") {
		return grantClient(ctx, op, args)
	}
	if op == "init" {
		return initConfig(ctx, args)
	}
	if op == "orca-mcp" {
		return orcaMCP(ctx, args)
	}
	if op == "mcp" {
		return mcp(ctx)
	}

	var sources providerSources
	if one(op, "doctor", "route-check", "calibrate", "serve", "nodes", "node-probe", "node-worker") {
		var err error
		sources, args, err = parseProviderSources(args)
		if err != nil {
			return err
		}
		if one(op, "node-probe", "node-worker") && len(args) != 0 {
			return errors.New("unexpected node arguments")
		}
		if one(op, "doctor", "route-check") {
			if len(args) != 0 {
				return errors.New("unexpected provider diagnostic arguments")
			}
			return diagnosticCLI(ctx, op, sources)
		}
	}
	if one(op, "calibrate", "serve", "coordinator", "project", "nodes", "node-probe", "node-exec", "node-worker", "node-receipt") {
		c, e := configWithSources(sources)
		if e != nil {
			return e
		}
		switch op {
		case "calibrate":
			return calibrateCLI(ctx, c, args)
		case "coordinator":
			return coordinatorCLI(ctx, c, args)
		case "serve":
			if sources != (providerSources{}) {
				if _, err := checkRoutes(ctx, c); err != nil {
					return err
				}
			}
			claim, err := claimOwner(c, args)
			if err != nil {
				return err
			}
			defer claim.release()
			return serve(ctx, c, claim.owner)
		case "node-worker":
			return serveWorkerChannel(ctx, c, os.Stdin, os.Stdout)
		case "nodes":
			return nodesCLI(ctx, c, args)
		case "project":
			return project(ctx, c, args)
		default:
			b, e := io.ReadAll(io.LimitReader(os.Stdin, MaxPayload+1))
			if e != nil {
				return e
			}
			return nodeStdio(ctx, c, op, b)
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
			q.Policy = &GoalPolicy{}
			fs.StringVar(&q.Policy.Autonomy, "autonomy", "L3", "L0 to L4")
			fs.StringVar(&q.Policy.GoalID, "goal-id", "", "existing goal for a new revision")
			scope := fs.String("scope", "", "relative write roots")
			protected := fs.String("protected", "", "protected relative paths")
			fs.IntVar(&q.Policy.Budget.MaxRepairs, "max-repairs", 0, "repair limit")
			if e = fs.Parse(args); e != nil {
				return e
			}
			q.Goal = strings.Join(fs.Args(), " ")
			if *scope != "" {
				q.Policy.Scope = strings.Split(*scope, ",")
			}
			if *protected != "" {
				q.Policy.Protected = strings.Split(*protected, ",")
			}
			if *checks != "" {
				q.Checks = strings.Split(*checks, ",")
			}
			if q.Project == "" {
				c, err := config()
				if err != nil {
					return err
				}
				alias, root, err := currentProject(ctx, c, ".")
				if err != nil {
					return err
				}
				q.Project = alias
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
		case "receipt":
			if len(args) != 0 {
				return errors.New(usage)
			}
			b, e = call(ctx, "receipts/"+id, nil, "")
		case "turns":
			if len(args) > 2 {
				return errors.New(usage)
			}
			path += "/turns"
			if len(args) > 0 {
				path += "?after=" + url.QueryEscape(args[0])
			}
			if len(args) > 1 {
				path += "&through=" + url.QueryEscape(args[1])
			}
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
				r, snapshot, err := readRunSnapshot(ctx, id)
				if err != nil {
					return err
				}
				if one(r.State, "blocked", "paused", "ready", "cancelled", "choosing", "awaiting_review", "waiting") && !r.working() {
					if _, err := os.Stdout.Write(snapshot); err != nil {
						return err
					}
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
			if op == "decide" || op == "retry-review" {
				if len(args) != 2 {
					return errors.New(usage)
				}
				cmd.Task = args[0]
				cmd.Value = args[1]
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
