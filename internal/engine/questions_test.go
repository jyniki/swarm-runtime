package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/internal/auth"
	"github.com/jyniki/swarm-runtime/internal/store"
)

const (
	askID    = "35B97F96-5A83-480F-B7ED-51E130027005"
	cancelID = "45B97F96-5A83-480F-B7ED-51E130027005"
)

func questionFixture(t *testing.T) (*Engine, *Run) {
	t.Helper()
	return questionFixtureAt(t, "")
}

func questionFixtureAt(t *testing.T, url string) (*Engine, *Run) {
	t.Helper()
	c, req := goalDemo(t)
	g := inboxGrant(t, c)
	g.Questions = true
	c.Grants = []Grant{g}
	// All lifecycle tests use a local injected responder. Even a lost injection
	// must never point at a configured personal gateway.
	if url == "" {
		c.Providers = idleProviders(t)
	} else {
		c.Providers = nativeEndpoints(t, url)
	}
	policy, err := checkRoutes(t.Context(), c)
	must(t, err)
	en, err := engine(c)
	must(t, err)
	t.Cleanup(func() {
		en.mu.Lock()
		en.stop = true
		en.questions.stop()
		en.mu.Unlock()
		en.wg.Wait()
		en.store.close()
	})
	req.Base = g.Base
	req.Source = "studio"
	req.Commander = "codex"
	req.Context = "PRIVATE_ATTACHMENT"
	req.Policy.Autonomy = "L1"
	r := &Run{ID: uid(), Request: req, Path: g.Root, Revision: 1, Epoch: 1, State: "waiting", Tasks: req.Tasks, ModelPolicy: policy.Fingerprint, Instructions: []string{"PRIVATE_INSTRUCTION"}, Reason: "PRIVATE_LOG"}
	must(t, initGoal(r, c))
	must(t, os.MkdirAll(runDir(r.ID), 0700))
	must(t, en.store.record(r, "created", nil))
	return en, r
}

func callQuestion(t *testing.T, h http.Handler, path, key string, body any, want int) questionReceipt {
	t.Helper()
	method := "GET"
	if body != nil {
		method = "POST"
	}
	q := httptest.NewRequest(method, "/v1/"+path, bytes.NewReader(jsonBytes(body)))
	q.Header.Set("Authorization", "Bearer test-studio")
	auth.SetProtocol(q, auth.Instance("test-local-token"))
	if key != "" {
		q.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, q)
	if w.Code != want || strings.Contains(w.Body.String(), "PRIVATE_") {
		t.Fatalf("%s %s: got %d, want %d", method, path, w.Code, want)
	}
	var out questionReceipt
	if want == 200 {
		must(t, json.Unmarshal(w.Body.Bytes(), &out))
	}
	return out
}

func TestQuestionReplayAfterRevision(t *testing.T) {
	en, r := questionFixture(t)
	h := en.api("test-local-token")
	var calls atomic.Int32
	resume := make(chan struct{})
	en.questions.respond = func(ctx context.Context, c Config, p questionPrompt) (questionResult, error) {
		calls.Add(1)
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > time.Minute {
			t.Error("missing question deadline")
		}
		if strings.Contains(string(p.Input), "PRIVATE_") || !strings.Contains(string(p.Input), "@plan") {
			t.Error("unapproved question context")
		}
		select {
		case <-resume:
		case <-ctx.Done():
			return questionResult{}, ctx.Err()
		}
		return questionResult{Answer: "等待方案确认。", Sources: []string{"state"}}, nil
	}
	ask := "runs/" + r.ID + "/questions"
	in := questionInput{"为何等待？", 1, 1, 1}
	before, err := en.store.snapshot(r.ID)
	must(t, err)
	first := callQuestion(t, h, ask, askID, in, 200)
	if first.Status != "running" || first.ID != askID || first.Reserved != 1 {
		t.Fatal(first)
	}
	callQuestion(t, h, ask, askID, in, 200)
	callQuestion(t, h, ask, cancelID, in, 409)
	changed := in
	changed.Text = "另外的问题"
	callQuestion(t, h, ask, askID, changed, 409)
	after, err := en.store.snapshot(r.ID)
	must(t, err)
	if !bytes.Equal(jsonBytes(before.Run), jsonBytes(after.Run)) || countRequests(r.ID) != 1 {
		t.Fatal("question mutated the execution or spent twice")
	}
	r.Epoch++
	r.Revision++
	r.Goal.Revision++
	must(t, en.store.record(r, "test.revision", nil))
	close(resume)
	en.wg.Wait()
	for _, out := range []questionReceipt{callQuestion(t, h, "questions/"+askID, "", nil, 200), callQuestion(t, h, ask, askID, in, 200)} {
		if out.Status != "answered" || out.Revision != 1 || out.GoalRevision != 1 || out.Epoch != 1 || out.Answer != "等待方案确认。" || !slices.Equal(out.Sources, []string{"state"}) || calls.Load() != 1 {
			t.Fatal(out, calls.Load())
		}
	}
	run, err := en.store.get(r.ID)
	must(t, err)
	if run.Revision != 2 || len(run.Attempts) != 0 || len(run.Instructions) != 1 {
		t.Fatal("answer changed the Run")
	}
	page, err := en.store.visibleTurns(r.ID, 0, 0, &en.c.Grants[0])
	must(t, err)
	if len(page.Items) != 3 || page.Items[1].Kind != "question" || page.Items[2].Kind != "answer" || page.Items[2].ParentID != page.Items[1].ID || page.Items[2].Revision != 1 || page.Items[1].OperationID != askID || page.Items[2].OperationID != askID {
		t.Fatal("lost or misattributed question turn")
	}
	for _, omit := range []string{"ask", "control", "owner"} {
		revoked := en.c.Grants[0]
		switch omit {
		case "ask":
			revoked.Questions = false
		case "control":
			revoked.Control = false
		case "owner":
			revoked.Digest = digest([]byte("different-owner"))
		}
		visible, err := en.store.visibleTurns(r.ID, 0, 0, &revoked)
		must(t, err)
		if len(visible.Items) != 1 || visible.Items[0].Kind != "created" || visible.Through != page.Items[0].Seq {
			t.Fatalf("private question leaked after losing %s", omit)
		}
		if _, err := en.store.visibleTurns(r.ID, page.Items[1].Seq, page.Through, &revoked); err == nil {
			t.Fatal("accepted private cursor")
		}
	}
	en.c.Grants[0].Questions = false
	callQuestion(t, h, "questions/"+askID, "", nil, 403)
	callQuestion(t, h, ask, askID, in, 403)
}

func TestGoalRejectsRemovedMonetaryField(t *testing.T) {
	var budget GoalBudget
	if err := decode([]byte(`{"max_usd":0.01,"max_requests":4,"max_attempts":4,"max_seconds":60,"max_repairs":0}`), &budget); err == nil {
		t.Fatal("removed monetary field accepted")
	}
}

func TestQuestionCancelAndRestart(t *testing.T) {
	en, r := questionFixture(t)
	h := en.api("test-local-token")
	var calls atomic.Int32
	en.questions.respond = func(ctx context.Context, c Config, p questionPrompt) (questionResult, error) {
		calls.Add(1)
		<-ctx.Done()
		return questionResult{Answer: "late", Sources: []string{"state"}}, nil
	}
	ask := "runs/" + r.ID + "/questions"
	in := questionInput{"why?", 1, 1, 1}
	callQuestion(t, h, ask, askID, in, 200)
	for range 2 {
		out := callQuestion(t, h, "questions/"+askID+"/cancel", cancelID, object{}, 200)
		if out.Status != "cancelled" || out.Answer != "" {
			t.Fatal(out)
		}
	}
	en.wg.Wait()
	if calls.Load() != 1 || countRequests(r.ID) != 1 {
		t.Fatal("cancellation replay or refund")
	}
	after, err := en.store.get(r.ID)
	must(t, err)
	if after.State != "waiting" || after.CancelRequested || len(after.Attempts) > 0 {
		t.Fatal("cancel affected execution")
	}
	// Simulate a durable reservation left behind after an interrupted service.
	_, err = fixtureDB(t).Exec(`UPDATE questions SET status='running' WHERE id=?`, askID)
	must(t, err)
	en.store.close()
	restarted, err := engine(en.c)
	must(t, err)
	defer restarted.store.close()
	h = restarted.api("test-local-token")
	out := callQuestion(t, h, ask, askID, in, 200)
	if out.Status != "unknown" || out.Answer != "" {
		t.Fatal(out)
	}
	callQuestion(t, h, ask, "55B97F96-5A83-480F-B7ED-51E130027005", in, 409)
	if countRequests(r.ID) != 1 {
		t.Fatal("unknown inferred twice")
	}
}

func TestQuestionBounds(t *testing.T) {
	en, r := questionFixture(t)
	in := questionInput{"为什么？", 1, 1, 1}
	ask := "runs/" + r.ID + "/questions"
	var calls atomic.Int32
	en.questions.respond = func(ctx context.Context, c Config, p questionPrompt) (questionResult, error) {
		calls.Add(1)
		return questionResult{Answer: "unsupported", Sources: []string{"check:invented"}}, nil
	}
	h := en.api("test-local-token")
	for _, change := range []func(*Run){
		func(r *Run) { r.Goal.Budget.MaxRequests = 1 },
		func(r *Run) { r.Goal.Budget.MaxRequests = 6; r.Goal.PriorRequests = 5 },
		func(r *Run) { r.Deadline = 1 },
		func(r *Run) { r.Goal.Budget.MaxSeconds = 60; r.Deadline = 0 },
		func(r *Run) { r.ModelPolicy = "" },
		func(r *Run) { r.Epoch++ },
		func(r *Run) { r.Attempts = []*Attempt{{Status: "unknown"}} },
	} {
		var blocked Run
		must(t, json.Unmarshal(jsonBytes(r), &blocked))
		change(&blocked)
		must(t, en.store.record(&blocked, "test.limit", nil))
		callQuestion(t, h, ask, askID, in, 409)
	}
	must(t, en.store.record(r, "test.restore", nil))
	en.c.StudioDemo = true
	callQuestion(t, h, ask, askID, in, 409)
	en.c.StudioDemo = false
	en.c.Grants[0].Control = false
	callQuestion(t, h, ask, askID, in, 403)
	en.c.Grants[0].Control = true
	if calls.Load() != 0 || countRequests(r.ID) != 0 {
		t.Fatal("denied ask dispatched")
	}
	en.c.MaxRequests = 4
	for i := range 4 {
		id := fmt.Sprintf("%08d-5A83-480F-B7ED-51E130027005", i)
		if i == 3 {
			callQuestion(t, h, ask, id, in, 409)
			break
		}
		callQuestion(t, h, ask, id, in, 200)
		en.wg.Wait()
		out := callQuestion(t, h, "questions/"+id, "", nil, 200)
		if out.Status != "failed" || out.Answer != "" {
			t.Fatal("unsupported citation", out)
		}
	}
	if calls.Load() != 3 || countRequests(r.ID) != 3 {
		t.Fatal("execution request was not reserved")
	}
}

func TestQuestionNoFixedCount(t *testing.T) {
	en, r := questionFixture(t)
	h := en.api("test-local-token")
	var calls atomic.Int32
	en.questions.respond = func(context.Context, Config, questionPrompt) (questionResult, error) {
		calls.Add(1)
		return questionResult{Answer: "waiting", Sources: []string{"state"}}, nil
	}
	for i := range 6 {
		key := fmt.Sprintf("%08d-5A83-480F-B7ED-51E130027005", i)
		path := "runs/" + r.ID + "/questions"
		in := questionInput{"status?", 1, 1, 1}
		callQuestion(t, h, path, key, in, 200)
		en.wg.Wait()
		if out := callQuestion(t, h, path, key, in, 200); out.Status != "answered" || out.ID != key {
			t.Fatal(out)
		}
	}
	after, err := en.store.get(r.ID)
	must(t, err)
	if calls.Load() != 6 || countRequests(r.ID) != 6 || len(after.Attempts) != 0 || after.State != "waiting" {
		t.Fatal("questions spent twice or started execution")
	}
}

func TestQuestionStopsAtConfirmedRunQuota(t *testing.T) {
	en, r := questionFixture(t)
	a := &Attempt{ID: "failure", Kind: "plan", Task: "@plan", Epoch: r.Epoch, Revision: r.Revision, Status: "failed", Error: "stopped", Result: Result{Routes: []Route{{Failure: "quota_exhausted"}}}}
	r.State, r.Reason, r.Attempts = "blocked", "@plan: stopped", []*Attempt{a}
	if questionsAllowed(en.c, r) {
		t.Fatal("question still offered after confirmed quota exhaustion")
	}
	a.Epoch--
	if !questionsAllowed(en.c, r) {
		t.Fatal("stale failure prevented a question")
	}
}

func offersAsk(t *testing.T, h http.Handler, id string) bool {
	t.Helper()
	q := httptest.NewRequest("GET", "/v1/runs/"+id, nil)
	q.Header.Set("Authorization", "Bearer test-studio")
	auth.SetProtocol(q, auth.Instance("test-local-token"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, q)
	var view struct {
		Actions []string `json:"allowed_actions"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil {
		t.Fatalf("snapshot failed: %d", w.Code)
	}
	return slices.Contains(view.Actions, "ask")
}

func TestQuestionDuringModelRejection(t *testing.T) {
	for _, tc := range []struct {
		kind, code string
		allow      bool
	}{
		{"worker", "insufficient_quota", false},
		{"plan", "usage_limit_reached", false},
		{"worker", "rate_limit_exceeded", true},
	} {
		t.Run(tc.kind+"/"+tc.code, func(t *testing.T) {
			var generated, answers atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				generated.Add(1)
				w.WriteHeader(429)
				fmt.Fprintf(w, `{"error":{"code":%q}}`, tc.code)
			}))
			defer up.Close()
			en, r := questionFixtureAt(t, up.URL)
			r.Tasks[0].Action = "jcode"
			h := en.api("test-local-token")
			en.questions.respond = func(context.Context, Config, questionPrompt) (questionResult, error) {
				answers.Add(1)
				return questionResult{Answer: "waiting", Sources: []string{"state"}}, nil
			}
			path := "runs/" + r.ID + "/questions"
			in := questionInput{"status?", 1, 1, 1}
			callQuestion(t, h, path, askID, in, 200)
			en.wg.Wait()
			ready := make(chan *Relay, 1)
			release := make(chan struct{})
			finish := sync.OnceFunc(func() { close(release); en.wg.Wait() })
			defer finish()
			en.executors.controller = func(ctx context.Context, c Config, r *Run, a *Attempt) (Result, error) {
				p, err := newRelay(ctx, c, r, a)
				if err != nil {
					return Result{}, err
				}
				defer p.close()
				ready <- p
				<-release
				return Result{Routes: p.snapshot()}, errors.New("provider rejected")
			}
			en.executors.local = func(ctx context.Context, c Config, r *Run, _ Task, a *Attempt, _ []string) (Result, error) {
				return en.executors.controller(ctx, c, r, a)
			}
			work, endpoint, modelID := r.Tasks[0], "/chat/completions", en.c.Providers.WorkerModel
			if tc.kind == "plan" {
				work, endpoint, modelID = Task{ID: "@plan"}, "/responses", en.c.Providers.ControllerModel
			}
			must(t, en.launch(r, tc.kind, work, "local"))
			var p *Relay
			select {
			case p = <-ready:
			case <-time.After(3 * time.Second):
				t.Fatal("relay not started")
			}
			if !offersAsk(t, h, r.ID) {
				t.Fatal("missing ask before rejection")
			}
			q, err := http.NewRequestWithContext(t.Context(), "POST", p.addr+endpoint, bytes.NewReader(jsonBytes(object{"model": modelID})))
			must(t, err)
			q.Header.Set("Authorization", "Bearer "+p.token)
			res, err := http.DefaultClient.Do(q)
			must(t, err)
			res.Body.Close()
			if res.StatusCode != 429 || generated.Load() != 1 {
				t.Fatalf("model status %d", res.StatusCode)
			}
			if offersAsk(t, h, r.ID) != tc.allow {
				t.Error("wrong ask action while receipt pending")
			}
			if old := callQuestion(t, h, path, askID, in, 200); old.Status != "answered" || answers.Load() != 1 {
				t.Fatal("lost replay")
			}
			if tc.allow {
				callQuestion(t, h, path, cancelID, in, 200)
				return
			}
			callQuestion(t, h, path, cancelID, in, 409)
			finish()
			if offersAsk(t, h, r.ID) {
				t.Fatal("question reopened after receipt")
			}
			callQuestion(t, h, path, cancelID, in, 409)
			if countRequests(r.ID) != 2 || answers.Load() != 1 {
				t.Fatal("new request after confirmed quota")
			}
		})
	}
}

func TestQuestionQuotaWhileWaitingForReservation(t *testing.T) {
	en, r := questionFixture(t)
	quota := new(workerQuota)
	en.live[uid()] = slot{run: r.ID, quota: quota}
	en.questions.respond = func(context.Context, Config, questionPrompt) (questionResult, error) {
		t.Error("unexpected question")
		return questionResult{}, errQuestionUnknown
	}
	unlock, err := lockFile(t.Context(), filepath.Join(runDir(r.ID), "requests.lock"))
	must(t, err)
	unlock = sync.OnceFunc(unlock)
	defer unlock()
	g := &en.c.Grants[0]
	done := make(chan error, 1)
	go func() {
		_, err := en.askQuestion(t.Context(), g, r.ID, askID, questionInput{"status?", 1, 1, 1})
		done <- err
	}()
	for until := time.Now().Add(time.Second); ; {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
		tx, err := en.store.db.BeginWriteContext(ctx)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) {
			break
		}
		must(t, err)
		tx.Rollback()
		if time.Now().After(until) {
			t.Fatal("question never entered transaction")
		}
		time.Sleep(time.Millisecond)
	}
	quota.stop()
	unlock()
	if err := <-done; err == nil {
		t.Fatal("question admitted after quota")
	}
	_, _, err = en.questionByID(askID, g.Digest)
	page, e := en.store.visibleTurns(r.ID, 0, 0, g)
	must(t, e)
	if !errors.Is(err, store.ErrNotFound) || len(page.Items) != 1 || countRequests(r.ID) != 0 {
		t.Fatal("question, turn or reservation survived rollback")
	}
}

func TestQuestionAfterSiblingReconciliation(t *testing.T) {
	en, r := questionFixture(t)
	h := en.api("test-local-token")
	prior, err := en.store.snapshot(r.ID)
	must(t, err)
	if !en.questionAvailable(prior) {
		t.Fatal("question not available before failure")
	}
	a := &Attempt{ID: uid(), Kind: "worker", Node: "local", Task: "a", Epoch: r.Epoch, Revision: r.Revision, Status: "failed", Error: "provider rejected", Result: Result{Routes: []Route{{Status: 429, Failure: "quota_exhausted"}}}}
	b := &Attempt{ID: uid(), Kind: "worker", Node: "local", Task: "b", Epoch: r.Epoch, Revision: r.Revision, Status: "unknown"}
	r.State, r.Phase, r.Attempts = "running", "execute", []*Attempt{a, b}
	applyReceipt(r, a)
	applyReceipt(r, b)
	must(t, en.store.record(r, "recovered", nil))
	if en.questionAvailable(prior) || offersAsk(t, h, r.ID) {
		t.Fatal("stale or unresolved state allowed a question")
	}
	got, err := en.command(r.ID, Command{Op: "reconcile", Task: b.ID, Value: "confirmed-inactive", Epoch: r.Epoch, Revision: r.Revision}, uid())
	must(t, err)
	if got.blockingAttempt().modelFailure() != "quota_exhausted" || offersAsk(t, h, r.ID) {
		t.Error("reconciling another worker cleared the quota stop")
	}
	if _, err := en.command(r.ID, Command{Op: "retry", Task: b.Task, Epoch: r.Epoch, Revision: r.Revision}, uid()); err == nil {
		t.Error("accepted an unrelated retry while out of quota")
	}
}

func TestQuestionWithoutControllerKeyNoReservation(t *testing.T) {
	en, r := questionFixture(t)
	t.Setenv("SWARM_CONTROLLER_KEY", "")
	callQuestion(t, en.api("test-local-token"), "runs/"+r.ID+"/questions", askID, questionInput{"status?", 1, 1, 1}, http.StatusServiceUnavailable)
	_, _, err := en.questionByID(askID, en.c.Grants[0].Digest)
	if !errors.Is(err, store.ErrNotFound) || countRequests(r.ID) != 0 {
		t.Fatalf("blocked question persisted or spent budget: %v %d", err, countRequests(r.ID))
	}
}
func TestQuestionControllerRestrictedWire(t *testing.T) {
	c, _ := fixture(t)
	var calls atomic.Int32
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer PRIVATE_CONTROLLER" {
			t.Error("unexpected inference path or key")
		}
		var body object
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["tool_choice"] != "none" || string(jsonBytes(body["tools"])) != "[]" || body["model"] != "gpt-6.3-astra" || body["store"] != false || string(jsonBytes(body["reasoning"])) != `{"effort":"low"}` {
			t.Error("unexpected inference payload")
		}
		switch calls.Add(1) {
		case 2:
			http.Error(w, "test", 503)
			return
		case 3:
			reply(w, 429, object{"error": object{"code": "insufficient_quota"}})
			return
		}
		reply(w, 200, object{"id": "fake-id", "model": "gpt-6.3-astra", "status": "completed", "reasoning": object{"effort": "medium"}, "output": []object{{"type": "reasoning"}, {"type": "message", "role": "assistant", "content": []object{{"type": "output_text", "text": `{"answer":"unproven","sources":[]}`}}}}})
	}))
	defer svc.Close()
	c.Providers = nativeEndpoints(t, svc.URL)
	status, err := checkRoutes(t.Context(), c)
	must(t, err)
	p, err := buildQuestion(&Run{ModelPolicy: status.Fingerprint, Request: Request{Goal: "demo"}, Goal: &GoalState{Revision: 1}}, askID, "status?")
	must(t, err)
	result, err := askController(t.Context(), c, p)
	must(t, err)
	if result.Answer != insufficientEvidence || result.Route == nil || result.Route.CostKnown || result.Route.Response != "" || result.Route.Reported != "medium" || result.Route.Verification != "conflict" || result.Route.Sent != "low" || result.Route.Served != "gpt-6.3-astra" {
		t.Fatal(result)
	}
	if _, err = askController(t.Context(), c, p); !errors.Is(err, errQuestionUnknown) || calls.Load() != 2 {
		t.Fatal("retried uncertain inference", err)
	}
	for _, failure := range []string{"quota_exhausted"} {
		got, err := askController(t.Context(), c, p)
		if !errors.Is(err, errQuestionUnknown) || got.Answer != "" || got.Route == nil || got.Route.Reported != "unknown" || got.Route.Failure != failure {
			t.Errorf("expected %s with no answer, got %+v %v", failure, got.Route, err)
		}
	}
	c.DemoSessions = true
	if _, err = askController(t.Context(), c, p); err == nil || calls.Load() != 3 {
		t.Fatal("unexpected inference count", calls.Load())
	}
}

func TestQuestionKeysAndLostResponse(t *testing.T) {
	en, r := questionFixture(t)
	h := en.api("test-local-token")
	g := en.c.Grants[0]
	en.questions.respond = func(context.Context, Config, questionPrompt) (questionResult, error) {
		return questionResult{}, errQuestionUnknown
	}
	ask := "runs/" + r.ID + "/questions"
	in := questionInput{"等待哪个步骤？", 1, 1, 1}
	must(t, en.store.save(r, "test.command", nil, change{key: g.key(cancelID), fingerprint: "existing"}))
	callQuestion(t, h, ask, cancelID, in, 409)
	if countRequests(r.ID) != 0 {
		t.Fatal("reused command key incurred a charge")
	}
	callQuestion(t, h, ask, askID, in, 200)
	en.wg.Wait()
	if err := en.store.save(r, "test.command", nil, change{key: g.key(askID), fingerprint: "other"}); err == nil {
		t.Fatal("reused question key as a command")
	}
	if out := callQuestion(t, h, ask, askID, in, 200); out.Status != "unknown" || out.Error != "outcome_unknown" || offersAsk(t, h, r.ID) {
		t.Fatal(out)
	}
	callQuestion(t, h, ask, "55B97F96-5A83-480F-B7ED-51E130027005", in, 409)
	if countRequests(r.ID) != 1 {
		t.Fatal("replayed uncertain request")
	}
}

func TestUnlimitedQuestionsKeepCountingAndHonourExplicitLimits(t *testing.T) {
	en, r := questionFixture(t)
	r.Goal.PriorRequests = 170
	must(t, reserve(t.Context(), r.ID, en.c.MaxRequests, 129))
	if !questionsAllowed(en.c, r) {
		t.Fatal("default count blocked a question")
	}
	r.Goal.Budget.MaxRequests = 301
	if !questionsAllowed(en.c, r) {
		t.Fatal("two remaining requests should permit a question")
	}
	must(t, reserve(t.Context(), r.ID, questionLimit(en.c, r), 1))
	if questionsAllowed(en.c, r) {
		t.Fatal("last request reserved for execution")
	}
}
