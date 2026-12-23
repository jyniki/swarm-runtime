package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/jyniki/swarm-runtime/internal/auth"
)

func TestProgressReconnectAcrossRuns(t *testing.T) {
	c, repo := fixture(t)
	c.Roots = nil
	c.Projects = map[string]string{"demo": repo}
	c.DemoSessions = true
	c.Actions["verify"] = []string{"echo", "100 cases passed"}
	en, err := engine(c)
	must(t, err)
	defer en.store.close()
	ctx := context.Background()
	s := SessionRequest{Source: "orca", Environment: "demo", Conversation: "chat-a", Op: "start"}
	a, err := en.session(ctx, s)
	must(t, err)
	s.Conversation = "chat-b"
	b, err := en.session(ctx, s)
	must(t, err)
	s.Conversation, s.Op, s.After = "chat-a", "cancel", b.Cursor
	if _, err := en.session(ctx, s); err == nil {
		t.Fatal("foreign cursor allowed cancellation")
	}
	s.Op = "status"
	if _, err := en.session(ctx, s); err == nil {
		t.Fatal("foreign cursor accepted")
	}
	s.After = a.Cursor
	v, err := en.session(ctx, s)
	must(t, err)
	if v.State != a.State || len(v.Events) != 0 {
		t.Fatal(v)
	}
	s.Op = "cancel"
	end, err := en.session(ctx, s)
	must(t, err)
	handler := en.api("test")
	request := httptest.NewRequest("GET", "/v1/runs/"+a.ID, nil)
	request.Header.Set("Authorization", "Bearer test")
	auth.SetProtocol(request, auth.Instance("test"))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	var snap runSnapshot
	must(t, json.Unmarshal(response.Body.Bytes(), &snap))
	if snap.Run == nil || snap.EventCursor != end.Cursor || snap.ID != a.ID || snap.State != end.State {
		t.Fatal("inconsistent snapshot", snap)
	}
	get := func(query string, code int, headers ...string) []Event {
		t.Helper()
		q := httptest.NewRequest("GET", "/v1/runs/"+a.ID+"/events"+query, nil)
		q.Header.Set("Authorization", "Bearer test")
		auth.SetProtocol(q, auth.Instance("test"))
		for _, h := range headers {
			q.Header.Add("Last-Event-ID", h)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, q)
		if w.Code != code {
			t.Fatalf("expected %d, got %d: %s", code, w.Code, w.Body.String())
		}
		var events []Event
		if code == 200 {
			must(t, json.Unmarshal(w.Body.Bytes(), &events))
		}
		return events
	}
	for _, q := range []string{"?after=", "?after=no", "?after=-1", "?after=%2B1", "?after=0&after=2", "?after=9223372036854775808"} {
		get(q, 400)
	}
	get("?after=0", 400, "bogus")
	get("", 400, "1", "2")
	get(fmt.Sprintf("?after=%d", b.Cursor), 409)
	get("", 409, "9223372036854775807")
	last := strconv.FormatInt(a.Cursor, 10)
	events := get("?after=0", 200, last)
	if len(events) != len(end.Events) || len(events) == 0 || events[0].Seq <= b.Cursor || events[len(events)-1].Seq != end.Cursor {
		t.Fatal(events)
	}
	if len(get("?after="+last, 200, strconv.FormatInt(end.Cursor, 10))) != 0 {
		t.Fatal("duplicate events after reconnect")
	}
}

func TestDemoSessionRejectsOrphanReceipt(t *testing.T) {
	_, en := acpDemo(t, false)
	s := SessionRequest{Source: "t3", Environment: "demo", Conversation: uid(), Op: "start"}
	ref := s.ref()
	q := Request{Project: "demo", Goal: "Verify synthetic interval union", Commander: "manual", Mode: "local", Source: s.Source, Reference: ref, Tasks: []Task{{ID: "verify", Action: "verify", Goal: "Check against integer oracle"}}, Checks: []string{"verify"}}
	_, err := en.create(t.Context(), q, "session:start:"+ref)
	must(t, err)
	if _, err := en.session(t.Context(), s); err == nil {
		t.Fatal("repaired an unbound receipt")
	}
	id, err := en.store.db.SessionRun(ref)
	must(t, err)
	if id != "" {
		t.Fatal("unexpected binding")
	}
}

func TestDemoSessionIsolation(t *testing.T) {
	c, repo := fixture(t)
	c.Roots = nil
	c.Projects = map[string]string{"demo": repo}
	c.Actions["verify"] = []string{"echo", "100 cases passed"}
	c.Checks["verify"] = c.Actions["verify"]
	en, err := engine(c)
	must(t, err)
	ctx := context.Background()
	start := SessionRequest{Source: "orca", Environment: "demo", Conversation: "chat-A", Op: "start"}
	if _, err = en.session(ctx, start); err == nil {
		t.Fatal("demo sessions must be opt-in")
	}
	en.c.DemoSessions = true
	var wg sync.WaitGroup
	results := make(chan SessionView, 12)
	for range cap(results) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, e := en.session(ctx, start)
			if e != nil {
				t.Error(e)
				return
			}
			results <- v
		}()
	}
	wg.Wait()
	close(results)
	var id string
	for v := range results {
		if !v.OriginSession {
			t.Fatal("creator did not retain origin")
		}
		if id != "" && id != v.ID {
			t.Fatal("concurrent submissions duplicated run")
		}
		id = v.ID
	}
	ids, err := en.store.db.IDs(false)
	must(t, err)
	if len(ids) != 1 || ids[0] != id {
		t.Fatal(ids)
	}
	for _, change := range []string{"source", "env", "conversation"} {
		q := start
		q.Op = "status"
		switch change {
		case "source":
			q.Source = "multica"
		case "env":
			q.Environment = "other"
		case "conversation":
			q.Conversation = "chat-B"
		}
		if _, err = en.session(ctx, q); err == nil {
			t.Fatal("leak", change)
		}
	}
	// Re-open the database, then bind an independent host and check conflict handling.
	en.store.close()
	en, err = engine(c)
	must(t, err)
	defer en.store.close()
	en.c.DemoSessions = true
	a := start
	a.Op = "attach"
	a.Source = "multica"
	a.Run = id
	v, err := en.session(ctx, a)
	must(t, err)
	if v.ID != id || v.OriginSession {
		t.Fatal(v)
	}
	a.Run = uid()
	if _, err = en.session(ctx, a); err == nil {
		t.Fatal("overwrote existing binding")
	}
	a.Op = "status"
	a.Run = ""
	a.After = v.Cursor
	v, err = en.session(ctx, a)
	must(t, err)
	if len(v.Events) != 0 {
		t.Fatal("cursor duplicated events")
	}
	a.Op = "cancel"
	v, err = en.session(ctx, a)
	must(t, err)
	if v.State != "cancelling" {
		t.Fatal(v)
	}
	if _, err = os.Stat(filepath.Join(runDir(id))); err != nil {
		t.Fatal(err)
	}
}

func TestSessionHistoryAndFencing(t *testing.T) {
	c, repo := fixture(t)
	c.Roots = nil
	c.Projects = map[string]string{"demo": repo}
	c.DemoSessions = true
	c.Actions["verify"] = []string{"echo", "100 cases passed"}
	c.Checks["verify"] = c.Actions["verify"]
	en, err := engine(c)
	must(t, err)
	defer func() { en.store.close() }()
	invoke := func(op, rid, event string) (SessionView, error) {
		return en.session(context.Background(), SessionRequest{Source: "t3", Environment: "demo", Conversation: "thread-77", Op: op, Run: rid, Event: event})
	}
	first, err := invoke("start", "", "")
	must(t, err)
	next, err := invoke("new", "", "evt-1")
	must(t, err)
	lookup := SessionRequest{Source: "t3", Environment: "demo", Conversation: "thread-77", Op: "receipt", Event: "evt-1"}
	if view, err := en.session(t.Context(), lookup); err != nil || view.ID != next.ID {
		t.Fatal("missing recorded action", err)
	}
	lookup.Event = "missing"
	if _, err := en.session(t.Context(), lookup); err == nil {
		t.Fatal("unconfirmed action accepted")
	}
	if next.ID == first.ID {
		t.Fatal("fresh run was not created")
	}
	if _, err = invoke("cancel", first.ID, ""); err == nil {
		t.Fatal("cancelled stale pointer")
	}
	if _, err = invoke("use", uid(), "evt-2"); err == nil {
		t.Fatal("selected unrelated run")
	}
	_, err = invoke("use", first.ID, "evt-2")
	must(t, err)
	en.store.close()
	en, err = engine(c)
	must(t, err)
	replay, err := invoke("new", "", "evt-1")
	must(t, err)
	if replay.ID != next.ID {
		t.Fatal("replay did not return historical result")
	}
	h, err := invoke("history", "", "")
	must(t, err)
	if h.ID != first.ID || len(h.History) != 2 || h.History[0] != next.ID {
		t.Fatal(h)
	}
	if _, err = invoke("new", "", "evt-2"); err == nil {
		t.Fatal("event id reused for another operation")
	}
	if _, err = invoke("new", "", ""); err == nil {
		t.Fatal("missing event id accepted")
	}
	for _, id := range []string{first.ID, next.ID} {
		_, err = invoke("use", id, "select-"+id)
		must(t, err)
		v, e := invoke("cancel", id, "")
		must(t, e)
		if v.State != "cancelling" {
			t.Fatal(v)
		}
	}
}
