package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/internal/auth"
)

func inboxGrant(t *testing.T, c Config) Grant {
	t.Helper()
	root := c.Projects["sample"]
	base, err := verifyBase(t.Context(), root, "")
	must(t, err)
	return Grant{Client: "studio", Project: "sample", Root: root, Base: base, Digest: digest([]byte("test-studio")), Control: true}
}

func readInbox(t *testing.T, h http.Handler, query string, status int) inboxPage {
	t.Helper()
	q := httptest.NewRequest("GET", "/v1/inbox"+query, nil)
	q.Header.Set("Authorization", "Bearer test-studio")
	auth.SetProtocol(q, auth.Instance("test-local-token"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, q)
	if w.Code != status {
		t.Fatalf("%s: got HTTP %d, want %d", query, w.Code, status)
	}
	var p inboxPage
	if status == 200 {
		must(t, json.Unmarshal(w.Body.Bytes(), &p))
		if len(p.Snapshot) != 64 || p.Items == nil {
			t.Fatal("missing inbox snapshot or items")
		}
	}
	return p
}

func TestInboxDecisionDeliveryAcceptance(t *testing.T) {
	c, req := goalDemo(t)
	grant := inboxGrant(t, c)
	c.Grants = []Grant{grant}
	req.Source = "studio"
	req.Policy.Autonomy = "L2"
	en := start(t, c)
	h := en.api("test-local-token")
	r, err := en.create(context.Background(), req, "inbox")
	must(t, err)
	r = waitFor(t, en, r.ID, "waiting")
	first := readInbox(t, h, "?offset=0", 200)
	if first.Decisions != 1 || len(first.Items) != 1 || first.Items[0].Task != "@integration" || first.Items[0].Expires != r.Goal.Decisions[0].Expires {
		t.Fatal(first)
	}
	if seen := readInbox(t, h, "", 200); seen.Snapshot != first.Snapshot {
		t.Fatal("reading consumed the decision")
	}
	_, err = en.command(r.ID, Command{Op: "decide", Task: r.Goal.Decisions[0].ID, Value: "approve", Epoch: r.Epoch, Revision: r.Revision}, "approve")
	must(t, err)
	r = waitFor(t, en, r.ID, "ready")
	second := readInbox(t, h, "", 200)
	if second.Decisions != 0 || second.Reviews != 1 || len(second.Items) != 1 || second.Items[0].Category != "review" || second.Items[0].ID != r.ID {
		t.Fatal(second)
	}
	readInbox(t, h, "?snapshot="+first.Snapshot, 409)
	readonly := grant
	readonly.Control = false
	if p, e := en.inbox(t.Context(), []Grant{readonly}, 0, ""); e != nil || len(p.Items) != 0 {
		t.Fatal("read-only acceptance", p, e)
	}
	r.Goal.Evidence[0].Hash = "outdated"
	must(t, en.store.record(r, "test.invalid_evidence", nil))
	if p := readInbox(t, h, "", 200); len(p.Items) != 0 {
		t.Fatal("invalid receipts counted", p)
	}
	r.Goal.Evidence[0].Hash = r.Goal.DeliveryHash
	must(t, en.store.record(r, "test.restore_evidence", nil))
	_, err = en.command(r.ID, Command{Op: "accept", Value: r.Goal.DeliveryHash, Epoch: r.Epoch, Revision: r.Revision}, "accept")
	must(t, err)
	if p := readInbox(t, h, "", 200); len(p.Items) != 0 || p.Reviews != 0 {
		t.Fatal("accepted delivery still counted", p)
	}
	after, err := en.store.get(r.ID)
	must(t, err)
	if len(after.Attempts) != 3 || !after.Goal.Accepted {
		t.Fatal("inbox affected execution")
	}
}

func TestInboxScopePaginationAndExpiry(t *testing.T) {
	c, req := goalDemo(t)
	g := inboxGrant(t, c)
	readonly := g
	readonly.Project = "viewer"
	readonly.Control = false
	c.Projects[readonly.Project] = g.Root
	c.Grants = []Grant{readonly, g}
	en, err := engine(c)
	must(t, err)
	defer en.store.close()
	h := en.api("test-local-token")
	if !slices.Contains(readonly.caps(), "inbox") || slices.Contains((&Grant{Client: "multica"}).caps(), "inbox") {
		t.Fatal("incorrect Studio capability")
	}
	req.Base = g.Base
	req.Source = "studio"
	newRun := func(id string) *Run {
		r := &Run{ID: id, Request: req, Path: g.Root, Revision: 1, Epoch: 1, State: "waiting", Tasks: req.Tasks}
		must(t, initGoal(r, c))
		r.gate("a", "first")
		r.gate("b", "second")
		r.Goal.Decisions[1].Expires = time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
		return r
	}
	old := newRun("early")
	must(t, en.store.record(old, "created", nil))
	for _, kind := range []string{"viewer", "expired", "stale", "unknown", "origin", "base", "source", "path", "cancel", "closed"} {
		r := newRun(kind)
		switch kind {
		case "viewer":
			r.Request.Project = "viewer"
		case "expired":
			for i := range r.Goal.Decisions {
				r.Goal.Decisions[i].Expires = "2001-01-01T00:00:00Z"
			}
		case "stale":
			r.Epoch++
		case "unknown":
			r.Attempts = []*Attempt{{Status: "unknown"}}
		case "origin":
			r.Origin = "other"
		case "base":
			r.Request.Base = "other"
		case "source":
			r.Request.Source = "cli"
		case "path":
			r.Path = "other"
		case "cancel":
			r.CancelRequested = true
		case "closed":
			r.Goal.Accepted = true
		}
		must(t, en.store.record(r, "created", nil))
	}
	for i := range 505 {
		r := newRun(fmt.Sprintf("run-%03d", i))
		r.State = "running"
		r.Goal.Decisions = nil
		must(t, en.store.record(r, "created", nil))
	}
	recent, err := en.store.db.VisibleRuns(jsonBytes(c.Grants))
	must(t, err)
	if len(recent) != 500 || slices.ContainsFunc(recent, func(row map[string]string) bool { return row["id"] == old.ID }) {
		t.Fatal("bad recent history fixture")
	}
	page := readInbox(t, h, "", 200)
	if page.Active != 505 || page.Reviews != 0 || page.Decisions != 1 || len(page.Items) != 100 || page.Items[0].ID != old.ID || page.Items[0].Task != "b" {
		t.Fatalf("bad projection: %d decisions, %d reviews, %d active", page.Decisions, page.Reviews, page.Active)
	}
	snapshot := page.Snapshot
	seen := map[string]bool{}
	for {
		if page.Snapshot != snapshot || len(page.Items) > 100 {
			t.Fatal("invalid page")
		}
		for _, item := range page.Items {
			if seen[item.ID] {
				t.Fatal("duplicate", item.ID)
			}
			seen[item.ID] = true
		}
		if page.NextOffset == 0 {
			break
		}
		if page.NextOffset != len(seen) {
			t.Fatal("skipped rows")
		}
		page = readInbox(t, h, fmt.Sprintf("?offset=%d&snapshot=%s", page.NextOffset, snapshot), 200)
	}
	if len(seen) != 506 {
		t.Fatal(len(seen))
	}
	for _, query := range []string{"?offset=1", "?offset=0&offset=1", "?offset=-1", "?snapshot=invalid", "?snapshot=" + snapshot + "&snapshot=" + snapshot} {
		readInbox(t, h, query, 400)
	}
	readInbox(t, h, "?offset=506&snapshot="+snapshot, 409)
	old.State = "paused"
	must(t, en.store.record(old, "test.pause", nil))
	readInbox(t, h, "?offset=100&snapshot="+snapshot, 409)
	stopped := newRun("stopped")
	stopped.Request.Project = "viewer"
	stopped.State = "blocked"
	must(t, en.store.record(stopped, "created", nil))
	refreshed := readInbox(t, h, "", 200)
	if refreshed.Blocked != 2 || refreshed.Active != 505 || refreshed.Decisions != 0 || refreshed.Reviews != 0 || refreshed.Items[0].ID != stopped.ID || refreshed.Items[1].ID != old.ID {
		t.Fatal("blocked/paused mixed with actions or lost background work")
	}
	if refreshed.Items[0].Task != "" || refreshed.Items[0].Expires != "" {
		t.Fatal("read-only item leaked decision")
	}

}
