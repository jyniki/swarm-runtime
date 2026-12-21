package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestACPAndMCPDemoEventPages(t *testing.T) {
	opts, en := acpDemo(t, false)
	c := acpFixture(t, opts)
	defer c.end()
	session, _ := c.ask("session/new", object{"cwd": opts.root})
	sid := session["sessionId"].(string)
	c.ask("session/prompt", acpTextPrompt(sid, "/check"))
	ids, err := en.store.db.IDs(false)
	must(t, err)
	row, err := en.store.get(ids[0])
	must(t, err)
	for i := 0; i < 257; i++ {
		must(t, en.store.record(row, "offline", nil))
	}
	_, progress := c.ask("session/prompt", acpTextPrompt(sid, "/status"))
	if strings.Count(progress, ":offline") != 257 {
		t.Fatal("incomplete ACP event drain")
	}
	_, again := c.ask("session/prompt", acpTextPrompt(sid, "/check"))
	if strings.Contains(again, ":offline") {
		t.Fatal("ACP replayed committed cursor")
	}

	args := map[string]string{"id": row.ID}
	read := func() []Event {
		data, e := tool(context.Background(), "swarm_events", args)
		must(t, e)
		var page []Event
		must(t, json.Unmarshal(data, &page))
		if len(page) > 0 {
			args["after"] = strconv.FormatInt(page[len(page)-1].Seq, 10)
		}
		return page
	}
	count := 0
	for _, ev := range append(read(), read()...) {
		if ev.Type == "offline" {
			count++
		}
	}
	if count != 257 || len(read()) != 0 {
		t.Fatal("MCP cursor did not resume", count)
	}
	args["after"] = "-1"
	if _, e := tool(context.Background(), "swarm_events", args); e == nil {
		t.Fatal("invalid MCP cursor accepted")
	}
}

func TestACPConfirmedMutationAndSnapshotBoundary(t *testing.T) {
	_, root := fixture(t)
	opts := acpOptions{project: "sample", environment: "demo", root: root, wait: time.Second}
	rid := uid()
	var posts, gets atomic.Int32
	var req Request
	acpServer(t, http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Method == "POST" {
			if posts.Add(1) != 1 || q.URL.Path != "/v1/runs" {
				t.Error("unexpected resubmission")
			}
			if e := json.NewDecoder(q.Body).Decode(&req); e != nil {
				t.Error(e)
			}
			reply(w, 200, Run{ID: rid, Request: req, Path: root, State: "running"})
			return
		}
		a := Attempt{ID: "worker-1", Task: "build", Node: "local", Status: "running"}
		if strings.HasSuffix(q.URL.Path, "/events") {
			after, err := eventCursor(q)
			if err != nil {
				t.Error(err)
			}
			var page []Event
			for seq := after + 1; seq <= 258 && len(page) < 256; seq++ {
				ev := Event{Seq: seq, Run: rid, Type: "offline"}
				if seq == 257 {
					ev.Type = "attempt.started"
					ev.Data = a
				}
				if seq == 258 {
					ev.Type = "recovered"
				}
				page = append(page, ev)
			}
			reply(w, 200, page)
			return
		}
		n := gets.Add(1)
		if n == 1 {
			http.Error(w, "read unavailable", 503)
			return
		}
		high := int64(257)
		row := Run{ID: rid, Request: req, Path: root, State: "running", Tasks: []Task{{ID: a.Task}}, Attempts: []*Attempt{&a}}
		if n > 2 {
			high = 258
			row.State = "ready"
			a.Status = "done"
		}
		reply(w, 200, acpSnapshot{Run: row, EventCursor: &high})
	}))
	c := acpFixture(t, opts)
	defer c.end()
	session, _ := c.ask("session/new", object{"cwd": root})
	sid := session["sessionId"].(string)
	id := c.send("session/prompt", acpTextPrompt(sid, "start"))
	c.permit(true)
	_, confirmed := c.until(id)
	if !strings.Contains(confirmed, rid) || !strings.Contains(confirmed, "/status") {
		t.Fatal(confirmed)
	}
	status := func() string { _, s := c.ask("session/prompt", acpTextPrompt(sid, "/status")); return s }
	progress := status()
	if strings.Count(progress, ":offline") != 256 || !strings.Contains(progress, "257:attempt.started") || strings.Contains(progress, "recovered") || !strings.Contains(progress, `"status":"in_progress"`) {
		t.Fatal("snapshot leaked newer events", progress)
	}
	completed := status()
	if !strings.Contains(completed, "258:recovered") || strings.Count(completed, `"status":"completed"`) != 2 || !strings.Contains(completed, `"sessionUpdate":"tool_call_update"`) {
		t.Fatal("recovery left an open tool", completed)
	}
	again := status()
	if strings.Contains(again, "recovered") || strings.Contains(again, "tool_call_update") || strings.Contains(again, `"sessionUpdate":"plan"`) || posts.Load() != 1 {
		t.Fatal("replayed events or command", again)
	}
}
