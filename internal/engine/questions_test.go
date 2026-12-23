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
	"sync/atomic"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/internal/auth"
	"github.com/jyniki/swarm-runtime/internal/routing"
)

const (
	askID    = "35B97F96-5A83-480F-B7ED-51E130027005"
	cancelID = "45B97F96-5A83-480F-B7ED-51E130027005"
)

func questionFixture(t *testing.T) (*Engine, *Run) {
	t.Helper()
	c, req := goalDemo(t)
	g := inboxGrant(t, c)
	g.Questions = true
	c.Grants = []Grant{g}
	// All lifecycle tests use a local injected responder. Even a lost injection
	// must never point at a configured personal gateway.
	c.Magpie = "http://127.0.0.1:0/v1"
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
	r := &Run{ID: uid(), Request: req, Path: g.Root, Revision: 1, Epoch: 1, State: "waiting", Tasks: req.Tasks, ModelPolicy: digest([]byte("synthetic")), Instructions: []string{"PRIVATE_INSTRUCTION"}, Reason: "PRIVATE_LOG"}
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
	if first.Status != "running" || first.ID != askID || first.Reserved != 2 {
		t.Fatal(first)
	}
	callQuestion(t, h, ask, askID, in, 200)
	callQuestion(t, h, ask, cancelID, in, 409)
	changed := in
	changed.Text = "另外的问题"
	callQuestion(t, h, ask, askID, changed, 409)
	after, err := en.store.snapshot(r.ID)
	must(t, err)
	if !bytes.Equal(jsonBytes(before.Run), jsonBytes(after.Run)) || countRequests(r.ID) != 2 {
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
	if calls.Load() != 1 || countRequests(r.ID) != 2 {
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
	if countRequests(r.ID) != 2 {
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
		func(r *Run) { r.Goal.Budget.MaxRequests = 3 },
		func(r *Run) { r.Goal.PriorRequests = r.Goal.Budget.MaxRequests - 3 },
		func(r *Run) { r.Deadline = 0 },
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
	if calls.Load() != 3 || countRequests(r.ID) != 6 {
		t.Fatal("goal question limit bypassed")
	}
}

func TestQuestionControllerRestrictedWire(t *testing.T) {
	c, _ := fixture(t)
	bin := t.TempDir()
	c.Magpie = simulatedGateway(t, bin)
	script := filepath.Join(bin, "magpie")
	raw, err := os.ReadFile(script)
	must(t, err)
	catalog := jsonBytes(object{"models": []object{{"slug": routing.ControllerGroup, "default_reasoning_level": "low"}}})
	cfg := jsonBytes(object{"files": []object{{"path": "magpie-models.json", "content": string(catalog)}}})
	mock := ` agent) echo '` + string(cfg) + `';;
 usage) echo 'requested_model,response_id,served_model,cost_usd'; echo 'group/swarm-controller,fake-id,gpt-6.3-astra,0.001';;
 *) exit 4;;`
	must(t, os.WriteFile(script, []byte(strings.Replace(string(raw), " *) exit 4;;", mock, 1)), 0700))
	var calls atomic.Int32
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			var rows []object
			for _, model := range []string{routing.ControllerGroup, routing.WorkerGroup, routing.ControllerModel, routing.WorkerModel} {
				rows = append(rows, object{"id": model, "reasoning_levels": []string{"low", "high"}})
			}
			reply(w, 200, object{"data": rows})
			return
		}
		if r.Method != "POST" || r.URL.Path != "/v1/responses" || r.Header.Get("X-Session-Id") != askID {
			t.Error("unexpected inference path")
		}
		var body object
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["tool_choice"] != "none" || string(jsonBytes(body["tools"])) != "[]" || body["model"] != routing.ControllerGroup || body["store"] != false || string(jsonBytes(body["reasoning"])) != `{"effort":"low"}` {
			t.Error("unexpected inference payload")
		}
		w.Header().Set("X-Magpie-Classifier-Status", "ok")
		switch calls.Add(1) {
		case 2:
			http.Error(w, "test", 503)
			return
		case 3:
			w.Header().Set("X-Magpie-Classifier-Status", "timeout")
		case 4:
			w.Header().Del("X-Magpie-Classifier-Status")
		case 5:
			w.Header().Del("X-Magpie-Classifier-Status")
			reply(w, 429, object{"error": object{"code": "insufficient_quota"}})
			return
		}
		reply(w, 200, object{"id": "fake-id", "model": "gpt-6.3-astra", "status": "completed", "output": []object{{"type": "reasoning"}, {"type": "message", "role": "assistant", "content": []object{{"type": "output_text", "text": `{"answer":"unproven","sources":[]}`}}}}})
	}))
	defer svc.Close()
	c.Magpie = svc.URL + "/v1"
	status, err := checkRoutes(t.Context(), c)
	must(t, err)
	p := questionPrompt{ID: askID, Policy: status.Fingerprint, Input: []byte(`{}`)}
	result, err := askController(t.Context(), c, p)
	must(t, err)
	if result.Answer != insufficientEvidence || result.Route == nil || !result.Route.CostKnown || result.Route.Response != "" || result.Route.Effective != "unknown" {
		t.Fatal(result)
	}
	if _, err = askController(t.Context(), c, p); !errors.Is(err, errQuestionUnknown) || calls.Load() != 2 {
		t.Fatal("retried uncertain inference", err)
	}
	result, err = askController(t.Context(), c, p)
	if !errors.Is(err, errQuestionUnknown) || result.Answer != "" || result.Route == nil || result.Route.Failure != "classification failed" {
		t.Fatalf("classifier timeout produced answer or lost the failure: %+v %v", result, err)
	}
	for _, failure := range []string{"classification_unverified", "quota_exhausted"} {
		got, err := askController(t.Context(), c, p)
		if !errors.Is(err, errQuestionUnknown) || got.Answer != "" || got.Route == nil || got.Route.Failure != failure {
			t.Errorf("expected %s with no answer, got %+v %v", failure, got.Route, err)
		}
	}
	c.DemoSessions = true
	if _, err = askController(t.Context(), c, p); err == nil || calls.Load() != 5 {
		t.Fatal("demo sent inference")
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
	if out := callQuestion(t, h, ask, askID, in, 200); out.Status != "unknown" || out.Error != "outcome_unknown" || en.questionAvailable(r) {
		t.Fatal(out)
	}
	callQuestion(t, h, ask, "55B97F96-5A83-480F-B7ED-51E130027005", in, 409)
	if countRequests(r.ID) != 2 {
		t.Fatal("replayed uncertain request")
	}
}
