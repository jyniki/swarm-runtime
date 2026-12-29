package engine

import (
	"bytes"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/internal/delivery"
)

func TestReviewHistoryBindingAndAnchors(t *testing.T) {
	config, q := goalDemo(t)
	en := start(t, config)
	r, err := en.create(t.Context(), q, "review-history")
	must(t, err)
	r = waitFor(t, en, r.ID, "ready")
	r.Request.Source = "studio"
	a := r.latest("@integration")
	patch, err := loadPatch(a.Result.Patch, a.Result.Hash)
	must(t, err)
	part := delivery.Parts(patch)[0]
	row := bytes.Count(part[:bytes.Index(part, []byte("+first"))], []byte("\n"))
	note := delivery.Note{Path: "a", Line: "+1", Row: row, Text: "keep the original value"}
	command := func(notes ...delivery.Note) Command {
		return Command{Op: "message", Task: a.Result.Hash, Value: reviewHeader + "1\n" + string(jsonBytes(notes))}
	}
	must(t, validateReviewFeedback(r, command(note)))
	if validateReviewFeedback(r, command(note, note)) == nil {
		t.Fatal("duplicate note accepted")
	}
	note.Row--
	if validateReviewFeedback(r, command(note)) == nil {
		t.Fatal("wrong patch row accepted")
	}
	note.Row++
	note.Path = "outside"
	if validateReviewFeedback(r, command(note)) == nil {
		t.Fatal("unknown file accepted")
	}
	r.archivePlan("user_revision")
	r.Goal.Revision++
	r.Revision++
	r.Epoch++
	r.Goal.Reset(time.Now())
	// Identical bytes in a new epoch; both sets of receipts must be valid.
	next := *a
	next.Epoch, next.Revision = r.Epoch, r.Revision
	next.Checks = map[string]string{}
	if r.checkReceipt(&next, a.Result.Hash, "pair") != "" {
		t.Fatal("missing current workers admitted")
	}
	for _, source := range r.Attempts {
		if source.Kind != "worker" {
			continue
		}
		worker := *source
		worker.ID, worker.Epoch, worker.Revision = uid(), r.Epoch, r.Revision
		r.Attempts = append(r.Attempts, &worker)
	}
	for _, check := range r.Request.Checks {
		next.Checks[check] = r.checkReceipt(&next, a.Result.Hash, check)
	}
	r.Attempts = append(r.Attempts, &next)
	must(t, r.judgeGoal())
	p := url.Values{"goal": {r.Goal.ID}, "base": {r.Request.Base}, "revision": {"2"}, "offset": {"0"},
		"current_epoch": {"2"}, "current_goal_revision": {"2"}, "current_hash": {a.Result.Hash},
		"previous_revision": {"1"}, "previous_epoch": {"1"}, "previous_goal_revision": {"1"}, "previous_hash": {a.Result.Hash}}
	view, err := deliveryView(t.Context(), r, httptest.NewRequest("GET", "/?"+p.Encode(), nil))
	must(t, err)
	files := view["files"].([]object)
	if view["previous_revision"] != 1 || len(files) != 2 || files[0]["diff"] != string(part) || view["worktree"] != nil {
		t.Fatal("wrong historical page")
	}
	for key, values := range p {
		saved := values[0]
		p.Set(key, "stale")
		if historyPage(r, p) != nil {
			t.Fatalf("accepted stale %s", key)
		}
		p.Set(key, saved)
	}
	p.Set("offset", strconv.Itoa(len(files)))
	if historyPage(r, p) != nil {
		t.Fatal("accepted invalid offset")
	}
	p.Set("offset", "0")
	r.Request.Source = "orca"
	if historyPage(r, p) != nil {
		t.Fatal("accepted another source")
	}
}
