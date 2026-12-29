package engine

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
	"unicode"

	"github.com/jyniki/swarm-runtime/internal/modelkit"
	"github.com/jyniki/swarm-runtime/internal/plan"
	"github.com/jyniki/swarm-runtime/internal/store"
	"github.com/jyniki/swarm-runtime/internal/workers"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

const Version = protocol.RuntimeVersion
const Protocol = protocol.Version
const MaxPayload = protocol.MaxPayload

var safeID = regexp.MustCompile(plan.IDPattern)
var hashRE = regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`)

func validInstance(s string) bool { return regexp.MustCompile(`^[a-f0-9]{24}$`).MatchString(s) }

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

type Config struct {
	Format        string              `json:"format"`
	Instance      string              `json:"instance"`
	Grants        []Grant             `json:"client_grants,omitempty"`
	StudioDemo    bool                `json:"studio_demo,omitempty"`
	DemoSessions  bool                `json:"demo_sessions,omitempty"`
	DefaultChecks map[string][]string `json:"project_checks,omitempty"`
	RequireChecks bool                `json:"require_checks"`

	Publish          map[string]string   `json:"candidate_push_remote,omitempty"`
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
	MaxAttempts      int                 `json:"max_attempts,omitempty"`
	MaxSeconds       int                 `json:"max_run_seconds,omitempty"`
	MaxRequests      int                 `json:"max_inference_requests,omitempty"`
	Providers        adapter.Endpoints   `json:"providers"`
	CommanderAdapter string              `json:"commander_adapter"`
	WorkerAdapter    string              `json:"worker_adapter"`
	ProviderProfile  string              `json:"provider_profile"`
	JcodeTools       string              `json:"jcode_tools"`
	adapters         *adapterRegistry
	keySources       providerSources
	workerQuota      *workerQuota
}
type Node struct {
	ModelAccess string            `json:"model_access,omitempty"`
	Fetch       map[string]string `json:"candidate_fetch_remote,omitempty"`
	Host        string            `json:"host"`
	Binary      string            `json:"binary"`
	Projects    []string          `json:"projects"`
	Slots       int               `json:"slots"`
}

func (n Node) modelAccess() string {
	if n.ModelAccess == "" {
		return "coordinator"
	}
	return n.ModelAccess
}

func defaults() Config {
	return Config{Projects: map[string]string{}, Roots: []string{"~/.swarm/projects"}, Nodes: map[string]Node{}, Actions: map[string][]string{}, Checks: map[string][]string{}, Commander: "codex", CommanderAdapter: adapter.Codex, WorkerAdapter: adapter.Jcode, ProviderProfile: adapter.Native, Workspace: "git", Worktrees: "~/.codex/worktrees", Parallel: 4, WriteSlots: 2, IntegrationSlots: 1, Timeout: 600, MaxTasks: 32, JcodeTools: "read,glob,grep,write,apply_patch"}
}
func config() (Config, error) {
	return configWithSources(providerSources{})
}
func configWithSources(sources providerSources) (Config, error) {
	c := defaults()
	// Never fill missing bindings from defaults on disk.
	c.CommanderAdapter, c.WorkerAdapter, c.ProviderProfile = "", "", ""
	b, e := os.ReadFile(filepath.Join(home(), "config.json"))
	if e != nil {
		return c, e
	}
	if e = decode(b, &c); e != nil {
		return c, e
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(b, &fields) != nil || !completeEndpoints(fields["providers"]) || (c.Providers != (adapter.Endpoints{}) && !c.Providers.ModelsConfigured()) {
		return c, errors.New("providers must specify two URLs and two provider/model names")
	}
	if c.Format != Protocol || !validInstance(c.Instance) {
		return c, errors.New("configuration requires swarm/6 format and instance; use an empty directory")
	}
	if err := c.validateGrants(); err != nil {
		return c, err
	}
	if err := store.Validate(home(), c.Instance); err != nil {
		return c, err
	}
	if c.Parallel < 1 || c.WriteSlots < 1 || c.IntegrationSlots < 1 || c.MaxTasks < 1 || c.MaxAttempts < 0 || c.MaxRequests < 0 || c.Timeout < 1 || !validRunSeconds(c.MaxSeconds) {
		return c, errors.New("invalid execution limits")
	}
	c.keySources = sources
	if c.adapters, e = buildAdapterRegistry(c); e != nil {
		return c, e
	}
	if !one(c.Commander, "codex", "manual") {
		return c, errors.New("invalid commander")
	}
	if !one(c.Workspace, "auto", "layerfs", "git") {
		return c, errors.New("invalid workspace")
	}
	for id, n := range c.Nodes {
		if !one(n.modelAccess(), "coordinator", "direct") {
			return c, fmt.Errorf("invalid model access for node %q", id)
		}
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

type Task = plan.Task

type GoalContext struct {
	Text        string `json:"text"`
	Attachments []struct {
		Name string `json:"name"`
		Text string `json:"text"`
	} `json:"attachments,omitempty"`
}

func validateContext(raw string) error {
	if raw == "" {
		return nil
	}
	if len(raw) > 16<<10 {
		return errors.New("context exceeds 16 KiB")
	}
	var c GoalContext
	if err := decode([]byte(raw), &c); err != nil || len(c.Text) > 16<<10 {
		return errors.New("invalid goal context")
	}
	seen := map[string]bool{}
	for _, a := range c.Attachments {
		if a.Name == "" || len(a.Name) > 255 || strings.HasPrefix(a.Name, ".") || strings.ContainsAny(a.Name, `/\`) || strings.IndexFunc(a.Name, unicode.IsControl) >= 0 || seen[a.Name] || strings.ContainsRune(a.Text, '\x00') || one(strings.ToLower(a.Name), "studio.json", "multica.json", "orca.json") {
			return errors.New("invalid context attachment")
		}
		seen[a.Name] = true
	}
	return nil
}

type Request struct {
	Policy     *GoalPolicy `json:"policy,omitempty"`
	Project    string      `json:"project"`
	Goal       string      `json:"goal"`
	Acceptance string      `json:"acceptance"`
	Commander  string      `json:"commander"`
	Mode       string      `json:"mode"`
	Base       string      `json:"base"`
	Source     string      `json:"source"`
	Reference  string      `json:"reference"`
	Tasks      []Task      `json:"tasks,omitempty"`
	Checks     []string    `json:"checks,omitempty"`
	Context    string      `json:"context,omitempty"`
}
type Command = protocol.Command

type Route struct {
	modelkit.Evidence
	Agent             string  `json:"agent"`
	Provider          string  `json:"provider"`
	Protocol          string  `json:"protocol"`
	Reason            string  `json:"effort_reason"`
	Kind              string  `json:"kind"`
	Turn              int     `json:"turn"`
	Effective         string  `json:"effective_effort"`
	Routed            string  `json:"sent_model"`
	CostKnown         bool    `json:"cost_known,omitempty"`
	Failure           string  `json:"failure,omitempty"`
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

func (r *Route) UnmarshalJSON(data []byte) error {
	type routeFields Route
	var value struct {
		routeFields
		Usage json.RawMessage `json:"reasoning_tokens"`
	}
	if err := decode(data, &value); err != nil {
		return err
	}
	if len(value.Usage) == 0 {
		return errors.New("missing reasoning_tokens in provider receipt")
	}
	if err := json.Unmarshal(value.Usage, &value.ReasoningTokens); err != nil {
		return err
	}
	*r = Route(value.routeFields)
	return nil
}

type Result struct {
	Preserve        []string                 `json:"preserve,omitempty"`
	JcodeDiagnostic *workers.JcodeDiagnostic `json:"jcode_diagnostic,omitempty"`
	JcodeWriteCalls int                      `json:"jcode_write_calls,omitempty"`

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
	ContextHash  string            `json:"context_sha256,omitempty"`
	Tests        *TestProgress     `json:"tests,omitempty"`
	ReusedFrom   string            `json:"reused_from,omitempty"`
	FailureClass string            `json:"failure_class,omitempty"`
	Outputs      map[string]string `json:"check_outputs,omitempty"`
	Checks       map[string]string `json:"check_receipts,omitempty"`
	ID           string            `json:"id"`
	Task         string            `json:"task"`
	Kind         string            `json:"kind"`
	Node         string            `json:"node"`
	Epoch        int               `json:"epoch"`
	Revision     int               `json:"revision"`
	Status       string            `json:"status"`
	Started      string            `json:"started"`
	Ended        string            `json:"ended,omitempty"`
	Error        string            `json:"error,omitempty"`
	Result       Result            `json:"result"`
}
type Run struct {
	RevisionPending bool              `json:"revision_pending,omitempty"`
	WorkerModel     string            `json:"worker_model,omitempty"`
	WorkerProtocol  string            `json:"worker_protocol,omitempty"`
	Goal            *GoalState        `json:"goal,omitempty"`
	ModelPolicy     string            `json:"model_policy,omitempty"`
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

// Eligibility depends on this coordinator's action and node registrations.
func validatePlan(c Config, req Request, ts []Task, generated bool) error {
	if err := plan.Validate(ts, c.MaxTasks); err != nil {
		return err
	}
	for _, t := range ts {
		if !one(t.Action, "", "jcode") && (generated || len(c.Actions[t.Action]) == 0) {
			return fmt.Errorf("action not allowed: %q", t.Action)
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
	return nil
}
