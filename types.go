package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const Version = "1.1.0-rc.1"
const MaxPayload = 4 << 20

var safeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,95}$`)
var hashRE = regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`)

func uid() string {
	var b [12]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b[:])
}
func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func jsonBytes(v any) []byte {
	b, e := json.Marshal(v)
	if e != nil {
		panic(e)
	}
	return b
}
func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }
func expand(p string) string {
	if strings.HasPrefix(p, "~/") {
		h, _ := os.UserHomeDir()
		return filepath.Join(h, p[2:])
	}
	return p
}
func home() string {
	p := os.Getenv("SWARM_HOME")
	if p == "" {
		p = "~/.local/share/swarm"
	}
	a, _ := filepath.Abs(expand(p))
	return a
}
func atomicFile(p string, b []byte) error {
	f, e := os.CreateTemp(filepath.Dir(p), ".save-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), p)
}
func decode(b []byte, x any) error {
	if !json.Valid(b) {
		return errors.New("invalid JSON")
	}
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.DisallowUnknownFields()
	return d.Decode(x)
}

type Policy struct {
	Classifier string   `json:"classifier"`
	Models     []string `json:"models"`
	Rules      []struct {
		Intent string `json:"intent"`
		Model  string `json:"model"`
	} `json:"rules"`
}
type Config struct {
	DemoSessions  bool                `json:"demo_sessions,omitempty"`
	DefaultChecks map[string][]string `json:"project_checks,omitempty"`
	RequireChecks bool                `json:"require_checks"`

	Publish          map[string]string `json:"candidate_push_remote,omitempty"`
	Policy           *Policy           `json:"isolated_routing,omitempty"`
	sidecarEnv       []string
	Projects         map[string]string   `json:"projects"`
	Roots            []string            `json:"roots"`
	Nodes            map[string]Node     `json:"nodes"`
	Actions          map[string][]string `json:"actions"`
	Checks           map[string][]string `json:"checks"`
	Commander        string              `json:"commander"`
	Workspace        string              `json:"workspace"`
	Worktrees        string              `json:"worktrees"`
	Parallel         int                 `json:"parallel"`
	WriteSlots       int                 `json:"write_slots"`
	IntegrationSlots int                 `json:"integration_slots"`
	Timeout          int                 `json:"timeout_seconds"`
	MaxTasks         int                 `json:"max_tasks"`
	MaxAttempts      int                 `json:"max_attempts"`
	MaxSeconds       int                 `json:"max_run_seconds"`
	MaxRequests      int                 `json:"max_inference_requests"`
	Magpie           string              `json:"magpie"`
	Group            string              `json:"group"`
	CodexProfile     string              `json:"codex_profile,omitempty"`
	JcodeTools       string              `json:"jcode_tools"`
}
type Node struct {
	Fetch    map[string]string `json:"candidate_fetch_remote,omitempty"`
	Host     string            `json:"host"`
	Binary   string            `json:"binary"`
	Projects []string          `json:"projects"`
	Slots    int               `json:"slots"`
}

func defaults() Config {
	return Config{Projects: map[string]string{}, Roots: []string{"~/.swarm/projects"}, Nodes: map[string]Node{}, Actions: map[string][]string{}, Checks: map[string][]string{}, Commander: "codex", Workspace: "auto", Worktrees: "~/.codex/worktrees", Parallel: 4, WriteSlots: 2, IntegrationSlots: 1, Timeout: 600, MaxTasks: 32, MaxAttempts: 48, MaxSeconds: 7200, MaxRequests: 128, Magpie: "http://127.0.0.1:3425/v1", Group: "group/swarm-auto", JcodeTools: "read,glob,grep,write,apply_patch"}
}
func config() (Config, error) {
	c := defaults()
	b, e := os.ReadFile(filepath.Join(home(), "config.json"))
	if e != nil {
		return c, e
	}
	if e = decode(b, &c); e != nil {
		return c, e
	}
	if c.Parallel < 1 || c.WriteSlots < 1 || c.IntegrationSlots < 1 || c.MaxTasks < 1 || c.MaxAttempts < 1 || c.MaxRequests < 1 || c.Timeout < 1 || c.MaxSeconds < 1 {
		return c, errors.New("limits must be positive")
	}
	if !one(c.Commander, "codex", "claude-code", "manual") {
		return c, errors.New("invalid commander")
	}
	if !one(c.Workspace, "auto", "layerfs", "git") {
		return c, errors.New("invalid workspace")
	}
	for id, n := range c.Nodes {
		if !safeID.MatchString(id) || id == "local" || !safeID.MatchString(n.Host) || !regexp.MustCompile(`^(/[a-zA-Z0-9_.-]+)+$`).MatchString(n.Binary) || n.Slots < 1 {
			return c, fmt.Errorf("invalid SSH node %q", id)
		}
	}
	for k, cmd := range c.Actions {
		if !safeID.MatchString(k) || len(cmd) == 0 || k == "jcode" {
			return c, fmt.Errorf("invalid action %s", k)
		}
	}
	for k, cmd := range c.Checks {
		if !safeID.MatchString(k) || len(cmd) == 0 {
			return c, fmt.Errorf("invalid check %s", k)
		}
	}
	return c, nil
}
func one(s string, opts ...string) bool {
	for _, o := range opts {
		if s == o {
			return true
		}
	}
	return false
}

type Task struct {
	ID         string   `json:"id"`
	Goal       string   `json:"goal"`
	Depends    []string `json:"depends"`
	Write      []string `json:"write"`
	Node       string   `json:"node"`
	Action     string   `json:"action"`
	Acceptance string   `json:"acceptance"`
	Candidate  string   `json:"candidate,omitempty"`
}
type Request struct {
	Project    string   `json:"project"`
	Goal       string   `json:"goal"`
	Acceptance string   `json:"acceptance"`
	Commander  string   `json:"commander"`
	Mode       string   `json:"mode"`
	Base       string   `json:"base"`
	Source     string   `json:"source"`
	Reference  string   `json:"reference"`
	Tasks      []Task   `json:"tasks,omitempty"`
	Checks     []string `json:"checks,omitempty"`
	Context    string   `json:"context,omitempty"`
}
type Command struct {
	Op        string `json:"op"`
	Value     string `json:"value,omitempty"`
	Task      string `json:"task,omitempty"`
	Epoch     int    `json:"epoch,omitempty"`
	Revision  int    `json:"revision,omitempty"`
	Source    string `json:"source,omitempty"`
	Reference string `json:"reference,omitempty"`
}
type Route struct {
	PolicyFingerprint string  `json:"policy_fingerprint,omitempty"`
	Response          string  `json:"response_id,omitempty"`
	Request           string  `json:"request_id,omitempty"`
	Estimate          float64 `json:"estimated_usd,omitempty"`
	Model             string  `json:"model"`
	Requested         string  `json:"requested_effort"`
	Target            string  `json:"target_effort"`
	Sent              string  `json:"sent_effort"`
	Served            string  `json:"served_model"`
	Tokens            int     `json:"tokens,omitempty"`
	Status            int     `json:"status"`
}
type Result struct {
	SharedTrace *SharedTrace `json:"shared_trace,omitempty"`
	GitRef      string       `json:"git_ref,omitempty"`
	Commit      string       `json:"commit,omitempty"`
	Text        string       `json:"text,omitempty"`
	Patch       string       `json:"patch,omitempty"`
	Hash        string       `json:"sha256,omitempty"`
	Files       []string     `json:"files,omitempty"`
	Checkpoint  string       `json:"checkpoint,omitempty"`
	Path        string       `json:"path,omitempty"`
	Engine      string       `json:"engine,omitempty"`
	Routes      []Route      `json:"routes,omitempty"`
	Plan        []Task       `json:"plan,omitempty"`
	Passed      bool         `json:"passed,omitempty"`
	Session     string       `json:"session,omitempty"`
}
type Attempt struct {
	ID       string `json:"id"`
	Task     string `json:"task"`
	Kind     string `json:"kind"`
	Node     string `json:"node"`
	Epoch    int    `json:"epoch"`
	Revision int    `json:"revision"`
	Status   string `json:"status"`
	Started  string `json:"started"`
	Ended    string `json:"ended,omitempty"`
	Error    string `json:"error,omitempty"`
	Result   Result `json:"result"`
}
type Run struct {
	CancelRequested bool              `json:"cancel_requested,omitempty"`
	ID              string            `json:"id"`
	Created         string            `json:"created"`
	Updated         string            `json:"updated"`
	Path            string            `json:"path"`
	Origin          string            `json:"origin"`
	Request         Request           `json:"request"`
	Epoch           int               `json:"epoch"`
	Revision        int               `json:"revision"`
	State           string            `json:"state"`
	Phase           string            `json:"phase"`
	Reason          string            `json:"reason,omitempty"`
	Instructions    []string          `json:"instructions"`
	Tasks           []Task            `json:"tasks"`
	Attempts        []*Attempt        `json:"attempts"`
	Selections      map[string]string `json:"selections"`
	Summary         string            `json:"summary,omitempty"`
	Delivery        string            `json:"delivery,omitempty"`
	Requests        int               `json:"inference_requests"`
	Deadline        int64             `json:"deadline"`
	Pending         string            `json:"pending_commander,omitempty"`
}

func (r *Run) latest(task string) *Attempt {
	for i := len(r.Attempts) - 1; i >= 0; i-- {
		a := r.Attempts[i]
		if a.Revision == r.Revision && a.Task == task && a.Status != "superseded" {
			return a
		}
	}
	return nil
}
func (r *Run) working() bool {
	for _, a := range r.Attempts {
		if a.Status == "running" {
			return true
		}
	}
	return false
}
func (r *Run) task(id string) Task {
	for _, t := range r.Tasks {
		if t.ID == id {
			return t
		}
	}
	return Task{}
}
func pathOK(p string) bool {
	return p != "" && p != "." && !strings.HasPrefix(p, "-") && !strings.HasPrefix(p, "../") && p != ".." && !filepath.IsAbs(p) && filepath.Clean(p) == p && !strings.ContainsAny(p, "\x00\n\r\\") && !strings.Contains("/"+strings.ToLower(p)+"/", "/.git/")
}
func within(p string, roots []string) bool {
	for _, r := range roots {
		if p == r || strings.HasPrefix(p, r+"/") {
			return true
		}
	}
	return false
}
func overlap(a, b []string) bool {
	for _, v := range a {
		if within(v, b) {
			return true
		}
	}
	for _, v := range b {
		if within(v, a) {
			return true
		}
	}
	return false
}
func validatePlan(c Config, req Request, ts []Task, generated bool) error {
	if len(ts) == 0 || len(ts) > c.MaxTasks {
		return errors.New("empty or oversized plan")
	}
	ids := map[string]Task{}
	for _, t := range ts {
		if !safeID.MatchString(t.ID) || t.Goal == "" || ids[t.ID].ID != "" || len(t.Goal) > 24000 || t.Candidate != "" && !safeID.MatchString(t.Candidate) {
			return fmt.Errorf("invalid or duplicate task %q", t.ID)
		}
		ids[t.ID] = t
		if !one(t.Action, "", "jcode") && (generated || len(c.Actions[t.Action]) == 0) {
			return fmt.Errorf("action not allowed: %q", t.Action)
		}
		for _, p := range t.Write {
			if !pathOK(p) {
				return fmt.Errorf("unsafe scope %q", p)
			}
		}
		if !one(t.Node, "", "auto", "local") {
			n, ok := c.Nodes[t.Node]
			if !ok || !one(req.Project, n.Projects...) || req.Mode == "local" || len(t.Write) > 0 && !safeID.MatchString(n.Fetch[req.Project]) {
				return fmt.Errorf("unavailable node or remote write: %s", t.Node)
			}
		}
		if req.Mode == "remote" && t.Node == "local" {
			return errors.New("remote-only job cannot force local node")
		}
	}
	visiting, done := map[string]bool{}, map[string]bool{}
	var visit func(string) error
	visit = func(k string) error {
		if done[k] {
			return nil
		}
		if visiting[k] || ids[k].ID == "" {
			return fmt.Errorf("unknown dependency or cycle at %q", k)
		}
		visiting[k] = true
		for _, d := range ids[k].Depends {
			if ids[d].Candidate != "" {
				return errors.New("candidates must be leaves")
			}
			if e := visit(d); e != nil {
				return e
			}
		}
		done[k] = true
		return nil
	}
	for k := range ids {
		if e := visit(k); e != nil {
			return e
		}
	}
	return nil
}
