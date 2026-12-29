package engine

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Grant is server-side. The client descriptor never contains an administrator token.
type Grant struct {
	Questions     bool   `json:"questions,omitempty"`
	Client        string `json:"client"`
	Project       string `json:"project"`
	Root          string `json:"root"`
	Base          string `json:"base"`
	Origin        string `json:"origin"`
	Digest        string `json:"digest"`
	Control       bool   `json:"control"`
	ExecutionMode string `json:"execution_mode,omitempty"`
	NodePolicy    string `json:"node_policy,omitempty"`
}

// Pin the eligible peers at grant time. Changing a host or adding another
// worker to the project must not silently expand an existing Studio grant.
func (c Config) workerPolicy(project string) ([]string, string) {
	peers := map[string]Node{}
	var names []string
	for id, n := range c.Nodes {
		if one(project, n.Projects...) {
			names = append(names, id)
			peers[id] = Node{Host: n.Host, Binary: n.Binary, ModelAccess: n.modelAccess(), Fetch: map[string]string{project: n.Fetch[project]}}
		}
	}
	slices.Sort(names)
	if len(names) == 0 {
		return nil, ""
	}
	return names, digest(jsonBytes(peers))
}

func (g Grant) validExecution(c Config) bool {
	if g.ExecutionMode == "" {
		return g.NodePolicy == ""
	}
	if g.Client != "studio" || !g.Control || c.StudioDemo || !one(g.ExecutionMode, "hybrid", "remote") || g.Origin == "" || g.NodePolicy == "" {
		return false
	}
	_, fingerprint := c.workerPolicy(g.Project)
	return g.NodePolicy == fingerprint
}

func grantClient(ctx context.Context, client string, args []string) error {
	questions := client == "studio" && len(args) > 3 && args[len(args)-1] == "--questions"
	if questions {
		args = args[:len(args)-1]
	}
	if !((len(args) == 2 || len(args) == 3 || len(args) == 5) && args[0] == "grant" && (len(args) == 2 || args[2] == "--control")) {
		return errors.New("expected grant PROJECT [--control]")
	}
	mode := ""
	if len(args) == 5 {
		if client != "studio" || args[3] != "--mode" || !one(args[4], "hybrid", "remote") {
			return errors.New("expected studio grant PROJECT --control --mode hybrid|remote")
		}
		mode = args[4]
	}
	if _, err := config(); err != nil {
		return err
	}
	unlock, err := lockFile(ctx, filepath.Join(home(), "init.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	c, err := config()
	if err != nil {
		return err
	}
	project := args[1]
	if c.grant(client, project) != nil {
		return errors.New("refusing to replace a project grant")
	}
	root, err := resolve(ctx, c, project)
	if err != nil {
		return err
	}
	base, err := verifyBase(ctx, root, "")
	if err != nil {
		return err
	}
	if questions && (c.StudioDemo || c.DemoSessions) {
		return errors.New("questions disabled for synthetic sessions")
	}
	grant := Grant{Questions: questions, Client: client, Project: project, Root: root, Base: base, Origin: origin(ctx, root), Control: len(args) >= 3, ExecutionMode: mode}
	if mode != "" {
		_, grant.NodePolicy = c.workerPolicy(project)
		if !grant.validExecution(c) {
			return errors.New("remote execution needs a project origin and registered worker outside demo mode")
		}
	}
	if err := saveGrant(c, grant, address()); err != nil {
		return err
	}
	fmt.Println("restart swarmd to activate", filepath.Join(home(), client+".json"))
	return nil
}

func saveGrant(c Config, grant Grant, endpoint string) error {
	client := grant.Client
	file := filepath.Join(home(), client+".json")
	var existing *Grant
	for i := range c.Grants {
		if c.Grants[i].Client == client {
			existing = &c.Grants[i]
			break
		}
	}
	var desc struct{ Client, Protocol, Address, Instance, Token string }
	if existing != nil {
		info, err := os.Lstat(file)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			return errors.New("client descriptor missing or not private")
		}
		b, err := os.ReadFile(file)
		if err != nil || decode(b, &desc) != nil || desc.Protocol != Protocol || desc.Client != client || desc.Instance != c.Instance || desc.Address != endpoint || digest([]byte(desc.Token)) != existing.Digest {
			return errors.New("client descriptor mismatch")
		}
	} else {
		desc.Token = uid() + uid()
		descriptor := object{"client": client, "protocol": Protocol, "address": endpoint, "instance": c.Instance, "token": desc.Token}
		f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(jsonBytes(descriptor))
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			os.Remove(file)
			return errors.New("cannot save client descriptor")
		}
	}
	grant.Digest = digest([]byte(desc.Token))
	c.Grants = append(c.Grants, grant)
	b, err := json.MarshalIndent(c, "", "  ")
	if err == nil {
		err = atomicFile(filepath.Join(home(), "config.json"), b)
	}
	if err != nil {
		if existing == nil {
			os.Remove(file)
		}
		return err
	}
	return nil
}
func (s *Grant) valid(ctx context.Context, c Config) bool {
	root, e := resolve(ctx, c, s.Project)
	if e != nil || root != s.Root {
		return false
	}
	base, e := verifyBase(ctx, root, "")
	return e == nil && base == s.Base && origin(ctx, root) == s.Origin
}
func (s *Grant) matches(r *Run) bool {
	return r != nil && r.Request.Source == s.Client && r.Request.Project == s.Project && r.Request.Base == s.Base && r.Path == s.Root && r.Origin == s.Origin
}
func (s *Grant) key(k string) string { return "scoped:" + s.Digest + ":" + k }
func (s *Grant) caps() []string {
	caps := []string{"projects", "runs", "events", "delivery"}
	if s.Client == "studio" {
		caps = append(caps, "inbox", "turns", "node_probe", "repair_evidence_v2")
	}
	if s.Control {
		caps = append(caps, "submit", "context")
		if s.Client == "studio" {
			caps = append(caps, "commands")
		}
	}
	return caps
}
func (s *Grant) actions(r *Run) []string {
	actions, _ := s.actionsAt(r, time.Now())
	return actions
}

func (s *Grant) actionsAt(r *Run, at time.Time) ([]string, *GoalDecision) {
	out := []string{}
	var decision *GoalDecision
	if s.Client != "studio" || !s.Control || r.Goal == nil || r.CancelRequested {
		return out, nil
	}
	if one(r.State, "queued", "running") {
		out = append(out, "pause")
	}
	if r.State == "paused" {
		out = append(out, "resume")
	}
	if one(r.State, "running", "queued", "waiting", "paused", "blocked", "ready") {
		if r.State != "ready" {
			out = append(out, "cancel")
		}
		for _, a := range r.Attempts {
			if a.Status == "unknown" {
				return []string{}, nil
			}
		}
		if r.Request.Commander == "codex" && !r.Goal.Accepted {
			out = append(out, "message")
		}
		decision = r.nextDecision(at)
		if decision != nil {
			out = append(out, "decide")
		}
		if r.State == "ready" && r.Goal.Endpoint == "worktree" && r.Goal.Verified && !r.Goal.Accepted && r.Goal.DeliveryHash != "" {
			out = append(out, "accept")
		}
	}
	return out, decision
}

// The inbox counts runs, not individual gates. Show the earliest open gate
// whose inputs would still pass the decision command's binding check.
func (r *Run) nextDecision(at time.Time) *GoalDecision {
	var next *GoalDecision
	var deadline time.Time
	if r.Goal == nil || !one(r.State, "running", "queued", "waiting") {
		return nil
	}
	for i := range r.Goal.Decisions {
		d := &r.Goal.Decisions[i]
		if d.Status != "pending" || d.Resolved != "" || d.Revision != r.Revision {
			continue
		}
		expires, err := time.Parse(time.RFC3339Nano, d.Expires)
		if err == nil && at.Before(expires) && (deadline.IsZero() || expires.Before(deadline)) && d.Binding == r.decisionBinding(d.Task) {
			next, deadline = d, expires
		}
	}
	return next
}

func (c Config) grant(client, project string) *Grant {
	for i := range c.Grants {
		s := &c.Grants[i]
		if s.Client == client && s.Project == project {
			return s
		}
	}
	return nil
}
func (c Config) validateGrants() error {
	seen := map[[2]string]bool{}
	owners := map[string]string{}
	tokens := map[string]string{}
	for _, g := range c.Grants {
		pair := [2]string{g.Client, g.Project}
		_, e := hex.DecodeString(g.Digest)
		if (g.Questions && (g.Client != "studio" || !g.Control || c.StudioDemo || c.DemoSessions)) || !g.validExecution(c) || !one(g.Client, "orca", "studio", "multica") || !safeID.MatchString(g.Project) || !hashRE.MatchString(g.Base) || len(g.Digest) != 64 || e != nil || !filepath.IsAbs(g.Root) || seen[pair] || (owners[g.Digest] != "" && owners[g.Digest] != g.Client) || (tokens[g.Client] != "" && tokens[g.Client] != g.Digest) {
			return errors.New("invalid or conflicting project grant")
		}
		seen[pair] = true
		owners[g.Digest] = g.Client
		tokens[g.Client] = g.Digest
	}
	return nil
}
