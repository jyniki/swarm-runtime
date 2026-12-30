package engine

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"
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
