package engine

import (
	"context"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jyniki/swarm-runtime/internal/store"
	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

var questionID = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var errQuestionConflict = errors.New("question unavailable for this version, state or budget")

type questionInput struct {
	Text         string `json:"text"`
	Epoch        int    `json:"epoch"`
	Revision     int    `json:"revision"`
	GoalRevision int    `json:"goal_revision"`
}

type questionReceipt struct {
	ID           string `json:"id"`
	RunID        string `json:"run_id"`
	Epoch        int    `json:"epoch"`
	Revision     int    `json:"revision"`
	GoalRevision int    `json:"goal_revision"`
	Status       string `json:"status"`
	Reserved     int    `json:"reserved_requests"`
	questionResult
}

type questionResult struct {
	Answer  string   `json:"answer,omitempty"`
	Sources []string `json:"sources,omitempty"`
	Error   string   `json:"error,omitempty"`
	Route   *Route   `json:"route,omitempty"`
}

// All lifecycle operations except the responder itself are serialized under
// en.mu. No goroutine is entered in en.live or assigned an execution Attempt.
type questionService struct {
	active  map[string]questionJob
	respond func(context.Context, Config, questionPrompt) (questionResult, error)
}

type questionJob struct {
	goal   string
	cancel context.CancelFunc
}

func (s *questionService) stop() {
	for _, job := range s.active {
		job.cancel()
	}
}

func (en *Engine) recoverQuestions() error {
	return en.store.db.InterruptQuestions(jsonBytes(questionResult{Error: "interrupted"}))
}

// A side question consumes at most one turn (local assessment and one generation).
// Keep at least one further turn for execution and stop when the request quota is exhausted.
func questionLimit(c Config, r *Run) int {
	limit := goalRequestLimit(r.Goal, c.MaxRequests)
	if limit == 0 {
		return 0
	}
	if limit <= 1 {
		return -1
	}
	return limit - 1
}
func questionsAllowed(c Config, r *Run) bool {
	if c.StudioDemo || c.DemoSessions || r == nil || r.Goal == nil || r.Request.Source != "studio" || r.Request.Commander != "codex" || !safeID.MatchString(r.ID) {
		return false
	}
	if len(r.ModelPolicy) != 64 || !hashRE.MatchString(r.ModelPolicy) || r.CancelRequested || r.hasUnknown() || one(r.State, "cancelled", "cancelling") || !r.checksMatch(c) {
		return false
	}
	return c.Timeout > 0 && !r.expired() && r.blockingAttempt().modelFailure() != "quota_exhausted" && max(r.Requests, countRequests(r.ID)) < requestCeiling(questionLimit(c, r))
}

func (en *Engine) questionAvailable(snap runSnapshot) bool {
	en.mu.Lock()
	defer en.mu.Unlock()
	_, ok := en.questionAdmissionLocked(snap)
	return ok
}

func (en *Engine) questionAdmissionLocked(snap runSnapshot) (*workerQuota, bool) {
	r := snap.Run
	if en.stop || !questionsAllowed(en.c, r) || en.unrecorded[r.ID] {
		return nil, false
	}
	quota := en.liveQuotaLocked(r.ID)
	return quota, !quota.stopped() && en.store.db.QuestionAvailable(r.Goal.ID, r.ID, snap.EventCursor)
}

func (en *Engine) questionGrant(ctx context.Context, principal *Grant, id string) *Grant {
	r, err := en.store.get(id)
	if err != nil || r.Goal == nil {
		return nil
	}
	g := en.c.grant("studio", r.Request.Project)
	if g == nil || principal.Client != "studio" || g.Digest != principal.Digest || !g.Control || !g.Questions || !g.matches(r) || !g.valid(ctx, en.c) {
		return nil
	}
	return g
}

func (en *Engine) questionByID(id, owner string) (questionReceipt, string, error) {
	var out questionReceipt
	row, err := en.store.db.Question(id, owner)
	if err != nil {
		return out, "", err
	}
	out = questionReceipt{ID: id, RunID: row.RunID, Epoch: row.Epoch, Revision: row.Revision, GoalRevision: row.GoalRevision, Status: row.Status, Reserved: 1}
	err = decode(row.Payload, &out.questionResult)
	return out, row.Fingerprint, err
}

func (en *Engine) registerQuestions(m *http.ServeMux, principal *Grant) {
	if principal.Client != "studio" || !principal.Control {
		return
	}
	deny := func(w http.ResponseWriter) { problem(w, protocol.CodeAuthorizationDenied) }
	respond := func(w http.ResponseWriter, out questionReceipt, err error) {
		if errors.Is(err, errProviders) {
			problem(w, protocol.CodeUnavailable)
			return
		}
		if err != nil {
			problem(w, protocol.CodeConflict)
			return
		}
		reply(w, 200, out)
	}
	m.HandleFunc("POST /v1/runs/{id}/questions", func(w http.ResponseWriter, q *http.Request) {
		var in questionInput
		key := q.Header.Get("Idempotency-Key")
		id := q.PathValue("id")
		if !questionID.MatchString(key) || readBody(w, q, &in) != nil || strings.TrimSpace(in.Text) == "" || len(in.Text) > 4096 || strings.ContainsRune(in.Text, 0) {
			deny(w)
			return
		}
		g := en.questionGrant(q.Context(), principal, id)
		if g == nil {
			deny(w)
			return
		}
		out, err := en.askQuestion(q.Context(), g, id, key, in)
		respond(w, out, err)
	})
	fetch := func(w http.ResponseWriter, q *http.Request) {
		id := q.PathValue("id")
		if !questionID.MatchString(id) {
			deny(w)
			return
		}
		out, _, err := en.questionByID(id, principal.Digest)
		if err != nil || en.questionGrant(q.Context(), principal, out.RunID) == nil {
			deny(w)
			return
		}
		if q.Method == http.MethodPost {
			key := q.Header.Get("Idempotency-Key")
			var empty *struct{}
			if key == id || !questionID.MatchString(key) || readBody(w, q, &empty) != nil || empty == nil {
				deny(w)
				return
			}
			out, err = en.cancelQuestion(principal, id, key)
		}
		respond(w, out, err)
	}
	m.HandleFunc("GET /v1/questions/{id}", fetch)
	m.HandleFunc("POST /v1/questions/{id}/cancel", fetch)
}

func (en *Engine) askQuestion(ctx context.Context, g *Grant, id, key string, in questionInput) (questionReceipt, error) {
	en.mu.Lock()
	defer en.mu.Unlock()
	var out questionReceipt
	fp := digest(jsonBytes([]any{id, in}))
	if old, prior, err := en.questionByID(key, g.Digest); err == nil {
		if prior != fp {
			return out, errQuestionConflict
		}
		return old, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return out, err
	}
	snap, err := en.store.snapshot(id)
	r := snap.Run
	if err != nil || !g.Control || !g.Questions || !g.matches(r) {
		return out, errQuestionConflict
	}
	quota, allowed := en.questionAdmissionLocked(snap)
	if !allowed || r.Revision != in.Revision || r.Epoch != in.Epoch || r.Goal.Revision != in.GoalRevision {
		return out, errQuestionConflict
	}
	// A cancelled transport may still be unwinding. Do not overlap it with
	// the next user question even though its cancellation is already durable.
	for _, job := range en.questions.active {
		if job.goal == r.Goal.ID {
			return out, errQuestionConflict
		}
	}
	if _, err := checkRoutes(ctx, en.c); err != nil {
		return out, err
	}
	prompt, err := buildQuestion(r, key, in.Text)
	if err != nil {
		return out, err
	}
	tx, err := en.store.db.BeginWriteContext(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	err = tx.StartQuestion(g.key(key), key, g.Digest, r.Goal.ID, store.Question{RunID: id, Fingerprint: fp, Epoch: r.Epoch, Revision: r.Revision, GoalRevision: r.Goal.Revision, Payload: jsonBytes(questionResult{})})
	if err != nil {
		return out, err
	}
	turn, err := appendTurn(tx, r, "question", in.Text, key, "", "")
	if err != nil {
		return out, err
	}
	// Coordinate with live Worker/Controller relays. Never reimburse after an
	// uncertain commit: a crash may waste a reservation, never repeat an ask.
	lock, release := context.WithTimeout(ctx, 500*time.Millisecond)
	defer release()
	if err = reserveWithQuota(lock, id, questionLimit(en.c, r), 1, quota); err != nil {
		return out, err
	}
	if err = tx.Commit(); err != nil {
		return out, err
	}
	out = questionReceipt{ID: key, RunID: id, Epoch: r.Epoch, Revision: r.Revision, GoalRevision: r.Goal.Revision, Status: "running", Reserved: 1}
	if en.questions.active == nil {
		en.questions.active = map[string]questionJob{}
	}
	deadline := r.deadlineWithin(time.Duration(min(en.c.Timeout, 60)) * time.Second)
	job, cancel := context.WithDeadline(context.Background(), deadline)
	en.questions.active[key] = questionJob{goal: r.Goal.ID, cancel: cancel}
	en.wg.Add(1)
	go func() {
		defer en.wg.Done()
		defer cancel()
		en.answerQuestion(job, g, r, prompt, turn)
	}()
	return out, nil
}

func (en *Engine) cancelQuestion(g *Grant, id, key string) (questionReceipt, error) {
	en.mu.Lock()
	defer en.mu.Unlock()
	out, _, err := en.questionByID(id, g.Digest)
	if err != nil {
		return out, err
	}
	previous, err := en.store.db.Cancellation(g.key(key))
	if err == nil && previous == id {
		return out, nil
	}
	if !errors.Is(err, store.ErrNotFound) || out.Status != "running" {
		return out, errQuestionConflict
	}
	if err = en.store.db.CancelQuestion(g.key(key), id); err != nil {
		return out, err
	}
	if job, ok := en.questions.active[id]; ok {
		job.cancel()
	}
	out.Status = "cancelled"
	return out, nil
}

func (en *Engine) answerQuestion(ctx context.Context, g *Grant, r *Run, prompt questionPrompt, turn string) {
	respond := en.questions.respond
	if respond == nil {
		respond = askController
	}
	result, err := respond(ctx, en.c, prompt)
	status := "answered"
	switch {
	case ctx.Err() != nil || errors.Is(err, errQuestionUnknown):
		status = "unknown"
		result = questionResult{Error: "outcome_unknown", Route: result.Route}
	case err != nil || !prompt.validAnswer(result):
		status = "failed"
		result = questionResult{Error: "unverified_answer", Route: result.Route}
	case !g.Control || !g.Questions || !g.matches(r) || !g.valid(ctx, en.c):
		status = "failed"
		result = questionResult{Error: "project_changed", Route: result.Route}
	}
	en.mu.Lock()
	defer en.mu.Unlock()
	defer delete(en.questions.active, prompt.ID)
	if err := en.store.finishQuestion(r, prompt.ID, turn, status, result); err != nil {
		// A failed answer commit must never leave a locally finished job
		// reporting "running" indefinitely, or cause another paid request.
		if e := en.store.db.MarkUnknown(prompt.ID, jsonBytes(questionResult{Error: "receipt_unavailable"})); e != nil {
			log.Print("question receipt unavailable; reconciliation required")
		}
	}
}

func (s *Store) finishQuestion(r *Run, id, turn, status string, result questionResult) error {
	tx, err := s.db.BeginWrite()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	changed, err := tx.FinishQuestion(id, status, jsonBytes(result))
	if err != nil || !changed {
		return err // A durable cancellation wins against a late response.
	}
	if status == "answered" {
		if _, err = appendTurn(tx, r, "answer", result.Answer, id, turn, ""); err != nil {
			return err
		}
	}
	return tx.Commit()
}
