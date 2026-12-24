package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/jyniki/swarm-runtime/internal/auth"
	"github.com/jyniki/swarm-runtime/pkg/client"
	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

// Native chat identity must come from the host on every tool call. Neither
// model-supplied arguments nor a cached selection identify an Orca chat.
var nativeUUID = regexp.MustCompile(`^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)

type orcaGoal struct {
	bot, project string
	control      bool
}

func (o orcaGoal) chat(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	// --bot lists a selected bot; only the caller's own chat can identify it.
	read := func(action string, result any) (string, error) {
		out, err := exec.CommandContext(ctx, "orca", "bot", action, "--environment", "local", "--json").Output()
		if err != nil {
			return "", errors.New("Orca host context unavailable")
		}
		var envelope struct {
			OK     bool
			Result json.RawMessage
			Meta   struct{ RuntimeID string } `json:"_meta"`
		}
		if json.Unmarshal(out, &envelope) != nil || !envelope.OK || !nativeUUID.MatchString(envelope.Meta.RuntimeID) || json.Unmarshal(envelope.Result, result) != nil {
			return "", errors.New("invalid Orca identity")
		}
		return envelope.Meta.RuntimeID, nil
	}
	var host struct {
		Bot   string
		Chats []struct {
			ID     string
			Self   bool
			Closed *bool
		}
	}
	runtimeID, err := read("chats", &host)
	if err != nil {
		return "", err
	}
	var id string
	for _, c := range host.Chats {
		if c.Self {
			if id != "" || c.Closed == nil || *c.Closed || !nativeUUID.MatchString(c.ID) {
				return "", errors.New("ambiguous or closed chat")
			}
			id = c.ID
		}
	}
	if id == "" || strings.TrimSpace(host.Bot) == "" {
		return "", errors.New("no active chat")
	}
	var directory struct {
		Bots []struct {
			ID, Name string
			Paused   *bool
		}
	}
	listedBy, err := read("list", &directory)
	if err != nil {
		return "", err
	}
	if listedBy != runtimeID {
		return "", errors.New("Orca instance changed")
	}
	count := 0
	for _, b := range directory.Bots {
		if b.Name == host.Bot || b.ID == o.bot {
			if b.ID != o.bot || b.Name != host.Bot || b.Paused == nil || *b.Paused {
				return "", errors.New("wrong or inactive bot")
			}
			count++
		}
	}
	if count != 1 {
		return "", errors.New("ambiguous bot")
	}
	return digest(jsonBytes([]string{Protocol, "orca", o.bot, id, o.project})), nil
}
func (o orcaGoal) instructions() string {
	return "Orca: 查看进度、结果或交付时仅调用 goal_status；未绑定或无法查询时报告具体原因，不要启动任务。 Start only a user-requested goal. Each distinct new goal needs a unique key; retries must keep the original key."
}
func (o orcaGoal) tools() []object {
	spec := func(name, title, desc string, readOnly bool, args ...string) object {
		properties := object{}
		for _, k := range args {
			properties[k] = object{"type": "string", "minLength": 1}
		}
		return object{"name": name, "title": title, "description": desc, "annotations": object{"readOnlyHint": readOnly}, "inputSchema": object{"type": "object", "properties": properties, "required": append([]string{}, args...), "additionalProperties": false}}
	}
	list := []object{spec("goal_status", "查看 Swarm 进度与交付", "查看进度、状态、验收结果和交付位置。Read this chat’s latest goal and verified delivery. Never starts work.", true)}
	if o.control {
		list = append(list, spec("goal_start", "启动 Swarm 目标", "Start one authorized development goal in the pinned project. Reuse key for retries.", false, "goal", "key"))
	}
	return list
}

type orcaConnection struct {
	config Config
	grant  *Grant
	admin  *client.Client
}

func (o orcaGoal) connect(ctx context.Context) (*orcaConnection, error) {
	c, err := config()
	if err != nil {
		return nil, errors.New("configuration: check SWARM_HOME and the current Runtime format")
	}
	g := c.grant("orca", o.project)
	if g == nil {
		return nil, errors.New("authorization_denied: Orca project grant required")
	}
	if !g.valid(ctx, c) {
		return nil, errors.New("project_identity_mismatch: check the authorized repository, origin and baseline")
	}
	token, err := os.ReadFile(tokenFile())
	if err != nil {
		return nil, errors.New("unauthorized: Runtime credentials unavailable")
	}
	key := strings.TrimSpace(string(token))
	if auth.Instance(key) != c.Instance {
		return nil, errors.New("instance_mismatch: verify the selected Runtime installation")
	}
	admin, err := client.NewAdmin(address(), key)
	if err != nil {
		return nil, errors.New("configuration: check the loopback Runtime address")
	}
	return &orcaConnection{config: c, grant: g, admin: admin}, nil
}

func orcaReadError(err error) error {
	if errors.Is(err, client.ErrContract) {
		return errors.New("contract_mismatch: verify the Runtime protocol, instance and adapters")
	}
	var response *client.HTTPError
	if errors.As(err, &response) && one(response.Code, protocol.CodeUnauthorized, protocol.CodeAuthorizationDenied, protocol.CodeInstanceMismatch, protocol.CodeContractMismatch) {
		return fmt.Errorf("%s: verify the Runtime connection and project access", response.Code)
	}
	return errors.New("unavailable: cannot confirm Runtime status; reconnect before retrying")
}

func orcaBindingID(data []byte) (string, error) {
	invalid := errors.New("contract_mismatch: invalid chat binding response")
	if !json.Valid(data) {
		return "", invalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if first, _ := d.Token(); first != json.Delim('{') {
		return "", invalid
	}
	var bound *bool
	var id *string
	for d.More() {
		key, _ := d.Token()
		switch key {
		case "bound":
			if bound != nil || d.Decode(&bound) != nil || bound == nil {
				return "", invalid
			}
		case "id":
			if id != nil || d.Decode(&id) != nil || id == nil {
				return "", invalid
			}
		default:
			return "", invalid
		}
	}
	if bound == nil || id == nil || *bound != (*id != "") || (*bound && !safeID.MatchString(*id)) {
		return "", invalid
	}
	return *id, nil
}

func (o orcaGoal) tool(ctx context.Context, name string, args map[string]string) ([]byte, error) {
	if name != "goal_status" && name != "goal_start" || name == "goal_status" && len(args) != 0 || name == "goal_start" && (!o.control || len(args) != 2 || !safeID.MatchString(args["key"]) || strings.TrimSpace(args["goal"]) == "") {
		return nil, errors.New("invalid or unauthorized goal action")
	}
	ref, err := o.chat(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := o.connect(ctx)
	if err != nil {
		return nil, err
	}
	c, grant := conn.config, conn.grant
	var r Run
	if name == "goal_start" {
		if !grant.Control || c.StudioDemo {
			return nil, errors.New("control grant required")
		}
		req := Request{Goal: args["goal"], Project: o.project, Mode: "local", Base: grant.Base, Source: "orca", Reference: ref, Policy: &GoalPolicy{Autonomy: "L3"}}
		b, e := conn.admin.Call(ctx, "runs", req, "orca:"+ref+":"+args["key"])
		if e != nil || json.Unmarshal(b, &r) != nil {
			return nil, errors.New("goal not confirmed; check status before retry")
		}
	} else {
		data, e := conn.admin.Call(ctx, "orca/"+ref, nil, "")
		if e != nil {
			return nil, orcaReadError(e)
		}
		id, e := orcaBindingID(data)
		if e != nil {
			return nil, e
		}
		if id == "" {
			return nil, errors.New("no authorized goal in this chat")
		}
		data, e = conn.admin.Call(ctx, "runs/"+id, nil, "")
		if e != nil {
			return nil, orcaReadError(e)
		}
		if json.Unmarshal(data, &r) != nil || r.ID != id {
			return nil, errors.New("contract_mismatch: unexpected run response")
		}
	}
	if !grant.matches(&r) || r.Request.Source != "orca" || r.Request.Reference != ref || r.Goal == nil {
		return nil, errors.New("chat binding mismatch")
	}
	view := object{"id": r.ID, "state": r.State, "phase": r.Phase, "revision": r.Revision, "attempts": len(r.Attempts), "verified": r.Goal.Verified, "repairs": r.Goal.Repairs}
	if code := r.blockingAttempt().modelFailure(); code != "" {
		view["model_failure"] = code
	}
	if r.State == "ready" && r.Goal.Verified {
		if !r.checksMatch(c) || r.validateAcceptance() != nil || verifyDelivery(ctx, &r) != nil {
			return nil, errors.New("delivery changed; review required")
		}
		view["worktree"] = r.Delivery
		view["delivery_hash"] = r.Goal.DeliveryHash
		view["checks"] = r.Request.Checks
	}
	return jsonBytes(view), nil
}
func orcaMCP(ctx context.Context, args []string) error {
	var o orcaGoal
	fs := flag.NewFlagSet("orca-mcp", flag.ContinueOnError)
	fs.StringVar(&o.bot, "bot", "", "bot UUID")
	fs.StringVar(&o.project, "project", "", "authorized project")
	check := fs.Bool("check", false, "check native chat identity only; no Runtime connection")
	checkRuntime := fs.Bool("check-runtime", false, "check native chat, local project grant and Runtime health without dispatch")
	fs.BoolVar(&o.control, "allow-runs", false, "enable goal_start")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || (*check && *checkRuntime) || ((*check || *checkRuntime) && o.control) || !nativeUUID.MatchString(o.bot) || !safeID.MatchString(o.project) {
		return fmt.Errorf("orca-mcp --bot UUID --project NAME [--allow-runs | --check | --check-runtime]")
	}
	if *check || *checkRuntime {
		ref, err := o.chat(ctx)
		if err != nil {
			return err
		}
		result := object{"identity_verified": true, "reference": ref}
		if *checkRuntime {
			conn, err := o.connect(ctx)
			if err != nil {
				return err
			}
			data, err := conn.admin.Call(ctx, "health", nil, "")
			var health struct{ Running bool }
			if err != nil || json.Unmarshal(data, &health) != nil || !health.Running {
				return orcaReadError(err)
			}
			result["runtime_verified"], result["protocol"] = true, Protocol
			result["project"], result["control_granted"] = o.project, conn.grant.Control && !conn.config.StudioDemo
		}
		fmt.Println(string(jsonBytes(result)))
		return nil
	}
	return serveMCP(ctx, o)
}
