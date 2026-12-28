package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/internal/auth"
	"github.com/jyniki/swarm-runtime/internal/plan"
	"github.com/jyniki/swarm-runtime/internal/store"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func fixture(t *testing.T) (Config, string) {
	t.Helper()
	root := t.TempDir()
	real, e := filepath.EvalSymlinks(root)
	must(t, e)
	root = real
	t.Setenv("SWARM_HOME", filepath.Join(root, "state"))
	must(t, os.Mkdir(home(), 0700))
	must(t, store.Init(home(), auth.Instance("test-local-token")))
	p := filepath.Join(root, "fixture")
	must(t, os.Mkdir(p, 0700))
	ctx := context.Background()
	_, e = g(ctx, p, "init", "-q")
	must(t, e)
	must(t, os.WriteFile(filepath.Join(p, "start"), []byte("base\n"), 0600))
	_, e = g(ctx, p, "add", "start")
	must(t, e)
	_, e = g(ctx, p, "-c", "user.name=fixture", "-c", "user.email=tests@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture")
	must(t, e)
	c := defaults()
	c.Projects["sample"] = p
	c.Workspace = "git"
	c.Worktrees = filepath.Join(root, "trees")
	c.Actions = map[string][]string{
		"one": {"sh", "-c", `printf first > a`}, "two": {"sh", "-c", `printf second > b`}, "join": {"sh", "-c", `cat a b > combined`}, "escape": {"sh", "-c", `printf unexpected > bad`}, "different": {"sh", "-c", `printf alternate > a`}, "slow": {"sh", "-c", `sleep 2; echo done`}, "noop": {"cat", "start"}, "binary": {"sh", "-c", `rm start; printf '\000\001\003' > blob; chmod +x blob; ln -s blob link`}, "fail": {"false"}}
	c.Checks = map[string][]string{"verify": {"sh", "-c", `test "$(cat combined)" = firstsecond`}, "mutate": {"sh", "-c", "echo drift >> a"}}
	return c, p
}
func start(t *testing.T, c Config) *Engine {
	en, e := engine(c)
	must(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { en.loop(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done; en.store.close() })
	return en
}
func waitFor(t *testing.T, en *Engine, id string, states ...string) *Run {
	t.Helper()
	return waitForRevisions(t, en, id, 1, states...)
}
func waitForRevisions(t *testing.T, en *Engine, id string, revisions int, states ...string) *Run {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	last := 1
	var r *Run
	for time.Now().Before(deadline) {
		var e error
		r, e = en.store.get(id)
		must(t, e)
		if r.Revision > last && r.Revision <= revisions {
			last = r.Revision
			deadline = time.Now().Add(20 * time.Second)
		}
		if one(r.State, states...) {
			return r
		}
		if r.State == "blocked" {
			t.Fatal(r.Reason)
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timeout revision %d, %d attempts: %s %s %s", r.Revision, len(r.Attempts), r.Phase, r.State, r.Reason)
	return nil
}
func makeRun(ts ...Task) Request {
	return Request{Project: "sample", Goal: "exercise", Mode: "local", Commander: "manual", Tasks: ts}
}
func task(name, action string, write ...string) Task {
	return Task{ID: name, Goal: name, Action: action, Write: write}
}
func TestDAGAndReplay(t *testing.T) {
	c, repo := fixture(t)
	en := start(t, c)
	req := makeRun(task("a", "one", "a"), task("b", "two", "b"), task("merge", "join", "combined"))
	req.Tasks[2].Depends = []string{"a", "b"}
	req.Checks = []string{"verify"}
	r, e := en.create(context.Background(), req, "input")
	must(t, e)
	dup, e := en.create(context.Background(), req, "input")
	must(t, e)
	if r.ID != dup.ID {
		t.Fatal("duplicate")
	}
	req.Goal = "changed"
	if _, e = en.create(context.Background(), req, "input"); e == nil {
		t.Fatal("reused different request")
	}
	r = waitFor(t, en, r.ID, "awaiting_review")
	if len(r.Attempts) != 4 {
		t.Fatal("unexpected attempts")
	}
	content, e := os.ReadFile(filepath.Join(r.Delivery, "combined"))
	must(t, e)
	if string(content) != "firstsecond" {
		t.Fatal("wrong integration")
	}
	s, e := g(context.Background(), repo, "status", "--porcelain")
	must(t, e)
	if s != "" {
		t.Fatal("dirty source")
	}
	_, e = en.command(r.ID, Command{Op: "approve", Epoch: 1, Revision: 1, Value: "verified"}, "ok")
	must(t, e)
	events, e := en.store.db.Events(r.ID, 0)
	must(t, e)
	later, e := en.store.db.Events(r.ID, events[1].Seq)
	must(t, e)
	if len(later) != len(events)-2 {
		t.Fatal("cursor replay")
	}
}
func TestScopesChecksAndCycles(t *testing.T) {
	c, _ := fixture(t)
	en := start(t, c)
	ctx := context.Background()
	for _, q := range []Request{makeRun(task("a", "escape", "a")), makeRun(task("a", "noop", "a")), makeRun(task("b", "escape"))} {
		r, e := en.create(ctx, q, uid())
		must(t, e)
		r = waitFor(t, en, r.ID, "blocked")
		if r.Delivery != "" {
			t.Fatal("bad output accepted")
		}
	}
	q := makeRun(task("t", "one", "a"))
	q.Checks = []string{"mutate"}
	r, e := en.create(ctx, q, uid())
	must(t, e)
	r = waitFor(t, en, r.ID, "blocked")
	if !strings.Contains(r.Reason, "mutated") {
		t.Fatal(r.Reason)
	}
	q.Tasks[0].Depends = []string{"t"}
	if _, e = en.create(ctx, q, uid()); e == nil {
		t.Fatal("cycle accepted")
	}
	for _, bad := range []string{"../escape", "/etc", ".git/config", "x/../y", ".", "file\n"} {
		if plan.ValidPath(bad) {
			t.Fatal(bad)
		}
	}
}
func TestCandidateAndBinary(t *testing.T) {
	c, _ := fixture(t)
	en := start(t, c)
	a, b := task("a", "one", "a"), task("b", "different", "a")
	a.Candidate = "solution"
	b.Candidate = "solution"
	r, e := en.create(context.Background(), makeRun(a, b, task("files", "binary", "blob", "link", "start")), uid())
	must(t, e)
	waitFor(t, en, r.ID, "choosing")
	_, e = en.command(r.ID, Command{Op: "select", Value: "b", Epoch: 1, Revision: 1}, uid())
	must(t, e)
	r = waitFor(t, en, r.ID, "awaiting_review")
	content, e := os.ReadFile(filepath.Join(r.Delivery, "a"))
	must(t, e)
	if string(content) != "alternate" {
		t.Fatal("wrong candidate")
	}
	out, e := os.ReadFile(filepath.Join(r.Delivery, "link"))
	must(t, e)
	if string(out) != "\x00\x01\x03" {
		t.Fatal("binary")
	}
	if _, e = os.Stat(filepath.Join(r.Delivery, "start")); !os.IsNotExist(e) {
		t.Fatal("delete lost")
	}
}
func TestPauseResumeCancel(t *testing.T) {
	c, _ := fixture(t)
	en := start(t, c)
	a, b := task("wait", "slow"), task("next", "slow")
	b.Depends = []string{"wait"}
	r, e := en.create(context.Background(), makeRun(a, b), uid())
	must(t, e)
	waitFor(t, en, r.ID, "running")
	change := func(op string) { _, e := en.command(r.ID, Command{Op: op, Epoch: 1, Revision: 1}, uid()); must(t, e) }
	change("pause")
	r = waitFor(t, en, r.ID, "paused")
	if len(r.Attempts) != 1 {
		t.Fatal("not paused")
	}
	change("resume")
	waitFor(t, en, r.ID, "running")
	change("cancel")
	r = waitFor(t, en, r.ID, "cancelled")
	if r.working() {
		t.Fatal("still running")
	}
	if _, e = en.command(r.ID, Command{Op: "resume", Epoch: 1, Revision: 1}, uid()); e == nil {
		t.Fatal("bad epoch")
	}
}
func TestCrashAndUnknown(t *testing.T) {
	c, _ := fixture(t)
	en, e := engine(c)
	must(t, e)
	if _, e = engine(c); e == nil {
		t.Fatal("second coordinator")
	}
	r, e := en.create(context.Background(), makeRun(task("a", "one", "a")), "a")
	must(t, e)
	r.Attempts = []*Attempt{{ID: uid(), Task: "a", Kind: "worker", Revision: 1, Epoch: 1, Status: "running"}}
	must(t, en.store.record(r, "started", nil))
	en.store.close()
	en, e = engine(c)
	must(t, e)
	defer en.store.close()
	r, e = en.store.get(r.ID)
	must(t, e)
	if r.State != "blocked" || r.Attempts[0].Status != "unknown" {
		t.Fatal("unsafe replay")
	}
	if _, e = en.command(r.ID, Command{Op: "retry", Task: "a", Epoch: 1, Revision: 1}, uid()); e == nil {
		t.Fatal("unconfirmed replay")
	}
}
func TestAPIAuth(t *testing.T) {
	c, _ := fixture(t)
	en := start(t, c)
	for _, origin := range []string{"", "https://example.invalid"} {
		req := httptest.NewRequest(http.MethodPost, "/v1/runs", strings.NewReader("{}"))
		if origin != "" {
			req.Header.Set("Origin", origin)
			req.Header.Set("Authorization", "Bearer token")
		}
		w := httptest.NewRecorder()
		en.api("token").ServeHTTP(w, req)
		if w.Code != 401 {
			t.Fatal(w.Code)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/health", nil)
	req.Header.Set("Authorization", "Bearer token")
	auth.SetProtocol(req, auth.Instance("token"))
	w := httptest.NewRecorder()
	en.api("token").ServeHTTP(w, req)
	if !json.Valid(w.Body.Bytes()) || w.Code != 200 {
		t.Fatal(w.Code)
	}
	var health struct {
		Adapters map[string]string `json:"adapters"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &health); err != nil {
		t.Fatal(err)
	}
	if health.Adapters["commander"] != "codex" || health.Adapters["worker"] != "jcode" || health.Adapters["provider"] != "native" {
		t.Fatalf("unexpected adapter bindings: %#v", health.Adapters)
	}
}
func TestRemoteCapacity(t *testing.T) {
	c := defaults()
	c.Nodes["a"] = Node{Projects: []string{"sample"}, Slots: 1}
	c.Nodes["b"] = Node{Projects: []string{"sample"}, Slots: 3}
	en := Engine{c: c, live: map[string]slot{"1": {node: "a"}, "2": {node: "b"}, "3": {node: "b"}, "4": {node: "local"}}}
	for _, mode := range []string{"remote", "hybrid", "auto"} {
		node, err := en.node(&Run{Request: Request{Mode: mode, Project: "sample"}}, Task{})
		must(t, err)
		if node != "b" {
			t.Fatalf("%s selected %s while only remote b has a free slot", mode, node)
		}
	}
}

func TestGateHandoff(t *testing.T) {
	c, _ := fixture(t)
	en, e := engine(c)
	must(t, e)
	defer en.store.close()
	r, e := en.create(context.Background(), makeRun(task("a", "noop")), uid())
	must(t, e)
	cmd := Command{Op: "switch", Value: "claude-code", Epoch: 1, Revision: 1}
	if _, e = en.command(r.ID, cmd, "switch-1"); e == nil {
		t.Fatal("unapproved commander accepted")
	}
	after, e := en.store.get(r.ID)
	must(t, e)
	if after.Epoch != r.Epoch || after.State != r.State || after.Request.Commander != r.Request.Commander {
		t.Fatal("rejected transfer changed state")
	}
	late := &Attempt{Epoch: 0, Revision: r.Revision, Kind: "review", Status: "done", Result: Result{Passed: true}}
	applyReceipt(after, late)
	if late.Status != "superseded" || after.State != r.State {
		t.Fatal("stale approval")
	}
}
func TestSSHReceiptAndCandidate(t *testing.T) {
	c, repo := fixture(t)
	ctx := context.Background()
	bare := filepath.Join(filepath.Dir(repo), "hub.git")
	_, e := g(ctx, repo, "init", "--bare", "-q", bare)
	must(t, e)
	_, e = g(ctx, repo, "remote", "add", "origin", "https://example.invalid/lib")
	must(t, e)
	_, e = g(ctx, repo, "remote", "add", "hub", bare)
	must(t, e)
	sha, e := verifyBase(ctx, repo, "")
	must(t, e)
	originHash := origin(ctx, repo)
	a := &Attempt{ID: uid(), Task: "work", Node: "x"}
	job := dispatch{Protocol: Protocol, CommanderAdapter: "codex", WorkerAdapter: "jcode", ProviderProfile: "native", ID: a.ID, Run: uid(), Project: "sample", Base: sha, Origin: originHash, Task: task("work", "one", "a"), Timeout: 15}
	raw := jsonBytes(job)
	if _, e = node(ctx, c, raw, false); e == nil {
		t.Fatal("write not opted in")
	}
	c.Publish = map[string]string{"sample": "hub"}
	out, e := node(ctx, c, raw, false)
	must(t, e)
	if out.Error != "" {
		t.Fatal(out.Error)
	}
	again, e := node(ctx, c, raw, true)
	must(t, e)
	if out.Result.Commit != again.Result.Commit || out.Result.Patch != "" {
		t.Fatal("invalid receipt")
	}
	r := &Run{ID: job.Run, Path: repo, Tasks: []Task{job.Task}, Request: Request{Project: "sample", Base: sha}}
	must(t, os.MkdirAll(attemptDir(r, a), 0700))
	n := Node{Fetch: map[string]string{"sample": "hub"}}
	must(t, receiveCandidate(ctx, n, r, a, &again.Result))
	if again.Result.Patch == "" {
		t.Fatal("no patch")
	}
	r.Tasks[0].Write = []string{"other"}
	if e = receiveCandidate(ctx, n, r, a, &out.Result); e == nil {
		t.Fatal("mis-scoped result")
	}
}
func TestLayerFSShared(t *testing.T) {
	if os.Getenv("SWARM_TEST_LAYERFS") != "1" {
		t.Skip("set SWARM_TEST_LAYERFS=1 on supported hosts")
	}
	c, _ := fixture(t)
	c.Workspace = "layerfs"
	var fixtureRoot string
	t.Cleanup(func() {
		if fixtureRoot != "" {
			retireFixtureDaemon(t, fixtureRoot)
		}
	})
	en := start(t, c)
	r, e := en.create(context.Background(), makeRun(task("a", "one", "a"), task("b", "two", "b")), uid())
	must(t, e)
	fixtureRoot = filepath.Join(runDir(r.ID), "lf")
	r = waitFor(t, en, r.ID, "awaiting_review")
	for _, a := range r.Attempts[:2] {
		if a.Result.Checkpoint == "" {
			t.Fatal("missing checkpoint")
		}
	}
	marks, _ := filepath.Glob(filepath.Join(runDir(r.ID), "lf", "p*.ready"))
	if len(marks) != 1 {
		t.Fatal(marks)
	}
}
func TestApprovalRequiresSameBytes(t *testing.T) {
	c, _ := fixture(t)
	en := start(t, c)
	r, e := en.create(context.Background(), makeRun(task("a", "one", "a")), uid())
	must(t, e)
	r = waitFor(t, en, r.ID, "awaiting_review")
	must(t, os.WriteFile(filepath.Join(r.Delivery, "a"), []byte("not-reviewed"), 0600))
	if _, e = en.command(r.ID, Command{Op: "approve", Value: "ok", Epoch: 1, Revision: 1}, uid()); e == nil {
		t.Fatal("stale approval accepted")
	}
}
