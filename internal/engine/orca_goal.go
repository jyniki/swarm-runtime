package engine

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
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
	return "Orca: 查看进度、结果或交付时仅调用 goal_status；没有绑定就报告，不要启动任务。 Start only a user-requested goal. Each distinct new goal needs a unique key; retries must keep the original key."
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
func (o orcaGoal) tool(ctx context.Context, name string, args map[string]string) ([]byte, error) {
	if name != "goal_status" && name != "goal_start" || name == "goal_status" && len(args) != 0 || name == "goal_start" && (!o.control || len(args) != 2 || !safeID.MatchString(args["key"]) || strings.TrimSpace(args["goal"]) == "") {
		return nil, errors.New("invalid or unauthorized goal action")
	}
	ref, err := o.chat(ctx)
	if err != nil {
		return nil, err
	}
	c, err := config()
	grant := c.grant("orca", o.project)
	if err != nil || grant == nil || !grant.valid(ctx, c) {
		return nil, errors.New("pinned project grant required")
	}
	var r Run
	if name == "goal_start" {
		if !grant.Control || c.StudioDemo {
			return nil, errors.New("control grant required")
		}
		req := Request{Goal: args["goal"], Project: o.project, Mode: "local", Base: grant.Base, Source: "orca", Reference: ref, Policy: &GoalPolicy{Autonomy: "L3"}}
		b, e := call(ctx, "runs", req, "orca:"+ref+":"+args["key"])
		if e != nil || json.Unmarshal(b, &r) != nil {
			return nil, errors.New("goal not confirmed; check status before retry")
		}
	} else {
		data, e := call(ctx, "orca/"+ref, nil, "")
		var row struct{ ID string }
		if e != nil || json.Unmarshal(data, &row) != nil || row.ID == "" {
			return nil, errors.New("no authorized goal in this chat")
		}
		r, e = current(ctx, row.ID)
		if e != nil {
			return nil, errors.New("run unavailable")
		}
	}
	if !grant.matches(&r) || r.Request.Source != "orca" || r.Request.Reference != ref || r.Goal == nil {
		return nil, errors.New("chat binding mismatch")
	}
	view := object{"id": r.ID, "state": r.State, "phase": r.Phase, "revision": r.Revision, "attempts": len(r.Attempts), "verified": r.Goal.Verified, "repairs": r.Goal.Repairs}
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
	fs.BoolVar(&o.control, "allow-runs", false, "enable goal_start")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || (*check && o.control) || !nativeUUID.MatchString(o.bot) || !safeID.MatchString(o.project) {
		return fmt.Errorf("orca-mcp --bot UUID --project NAME [--allow-runs | --check]")
	}
	if *check {
		ref, err := o.chat(ctx)
		if err != nil {
			return err
		}
		fmt.Println(string(jsonBytes(object{"identity_verified": true, "reference": ref})))
		return nil
	}
	return serveMCP(ctx, o)
}
