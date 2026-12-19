package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// The question is durable before the first possible upstream request. An
// interrupted operation is never replayed by the scheduler or on startup.
const questionSchemaSQL = `CREATE TABLE questions(id TEXT PRIMARY KEY, owner TEXT NOT NULL, run TEXT NOT NULL, goal TEXT NOT NULL, fingerprint TEXT NOT NULL, epoch INTEGER NOT NULL, revision INTEGER NOT NULL, goal_revision INTEGER NOT NULL, status TEXT NOT NULL, result BLOB NOT NULL);
 CREATE INDEX questions_goal ON questions(goal,status);
 CREATE TABLE question_keys(key TEXT PRIMARY KEY, question TEXT NOT NULL, op TEXT NOT NULL);`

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
	_, err := en.store.db.Exec(`UPDATE questions SET status='unknown',result=? WHERE status='running'`, jsonBytes(questionResult{Error: "interrupted"}))
	return err
}

func questionKeyUsed(tx *sql.Tx, key string) (bool, error) {
	var used bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM question_keys WHERE key=?)`, key).Scan(&used)
	return used, err
}

func bindQuestionKey(tx *sql.Tx, key, id, op string) error {
	result, err := tx.Exec(`INSERT INTO question_keys(key,question,op) SELECT ?,?,? WHERE NOT EXISTS (SELECT 1 FROM commands WHERE key=?)`, key, id, op, key)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errQuestionConflict
	}
	return nil
}

// A side question consumes at most one turn (classification + generation).
// Keep at least one further turn for execution. A hard monetary limit cannot
// be guaranteed by this gateway, just as for normal execution attempts.
func questionLimit(c Config, r *Run) int {
	return min(c.MaxRequests, r.Goal.Budget.MaxRequests-r.Goal.PriorRequests) - 2
}
func questionsAllowed(c Config, r *Run) bool {
	if c.StudioDemo || c.DemoSessions || r == nil || r.Goal == nil || r.Request.Source != "studio" || r.Request.Commander != "codex" || !safeID.MatchString(r.ID) {
		return false
	}
	if len(r.ModelPolicy) != 64 || !hashRE.MatchString(r.ModelPolicy) || r.CancelRequested || r.hasUnknown() || one(r.State, "cancelled", "cancelling") || !r.checksMatch(c) {
		return false
	}
	return c.Timeout > 0 && r.Goal.Budget.MaxUSD == nil && time.Now().Unix() < r.Deadline && max(r.Requests, countRequests(r.ID)) <= questionLimit(c, r)-2
}

func (en *Engine) questionAvailable(r *Run) bool {
	if !questionsAllowed(en.c, r) {
		return false
	}
	var allowed bool
	err := en.store.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM goals WHERE id=? AND run=?) AND count(*) < 3
 AND count(*) FILTER (WHERE status IN ('running','unknown'))=0 FROM questions WHERE goal=?`, r.Goal.ID, r.ID, r.Goal.ID).Scan(&allowed)
	return err == nil && allowed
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
	var payload []byte
	var fp string
	err := en.store.db.QueryRow(`SELECT id,run,epoch,revision,goal_revision,status,result,fingerprint FROM questions WHERE id=? AND owner=?`, id, owner).Scan(&out.ID, &out.RunID, &out.Epoch, &out.Revision, &out.GoalRevision, &out.Status, &payload, &fp)
	if err == nil {
		out.Reserved = 2
		err = decode(payload, &out.questionResult)
	}
	return out, fp, err
}

func (en *Engine) registerQuestions(m *http.ServeMux, principal *Grant) {
	if principal.Client != "studio" || !principal.Control {
		return
	}
	deny := func(w http.ResponseWriter) { reply(w, 403, object{"error": "question or project unavailable"}) }
	respond := func(w http.ResponseWriter, out questionReceipt, err error) {
		if err != nil {
			reply(w, 409, object{"error": errQuestionConflict.Error()})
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
	} else if !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	r, err := en.store.get(id)
	if err != nil || en.stop || !g.Control || !g.Questions || !g.matches(r) || !en.questionAvailable(r) || r.Revision != in.Revision || r.Epoch != in.Epoch || r.Goal.Revision != in.GoalRevision {
		return out, errQuestionConflict
	}
	// A cancelled transport may still be unwinding. Do not overlap it with
	// the next user question even though its cancellation is already durable.
	for _, job := range en.questions.active {
		if job.goal == r.Goal.ID {
			return out, errQuestionConflict
		}
	}
	prompt, err := buildQuestion(r, key, in.Text)
	if err != nil {
		return out, err
	}
	tx, err := en.store.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if err = bindQuestionKey(tx, g.key(key), key, "ask"); err != nil {
		return out, err
	}
	_, err = tx.Exec(`INSERT INTO questions VALUES(?,?,?,?,?,?,?,?,'running',?)`, key, g.Digest, id, r.Goal.ID, fp, r.Epoch, r.Revision, r.Goal.Revision, jsonBytes(questionResult{}))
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
	if err = reserve(lock, id, questionLimit(en.c, r), 2); err != nil {
		return out, err
	}
	if err = tx.Commit(); err != nil {
		return out, err
	}
	out = questionReceipt{ID: key, RunID: id, Epoch: r.Epoch, Revision: r.Revision, GoalRevision: r.Goal.Revision, Status: "running", Reserved: 2}
	if en.questions.active == nil {
		en.questions.active = map[string]questionJob{}
	}
	deadline := minTime(time.Now().Add(time.Duration(min(en.c.Timeout, 60))*time.Second), time.Unix(r.Deadline, 0))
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
	var previous string
	err = en.store.db.QueryRow(`SELECT question FROM question_keys WHERE key=? AND op='cancel'`, g.key(key)).Scan(&previous)
	if err == nil && previous == id {
		return out, nil
	}
	if !errors.Is(err, sql.ErrNoRows) || out.Status != "running" {
		return out, errQuestionConflict
	}
	tx, err := en.store.db.Begin()
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if err = bindQuestionKey(tx, g.key(key), id, "cancel"); err != nil {
		return out, err
	}
	if _, err = tx.Exec(`UPDATE questions SET status='cancelled' WHERE id=? AND status='running'`, id); err != nil {
		return out, err
	}
	if err = tx.Commit(); err != nil {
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
		if _, e := en.store.db.Exec(`UPDATE questions SET status='unknown',result=? WHERE id=? AND status='running'`, jsonBytes(questionResult{Error: "receipt_unavailable"}), prompt.ID); e != nil {
			log.Print("question receipt unavailable; reconciliation required")
		}
	}
}

func (s *Store) finishQuestion(r *Run, id, turn, status string, result questionResult) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	changed, err := tx.Exec(`UPDATE questions SET status=?,result=? WHERE id=? AND status='running'`, status, jsonBytes(result), id)
	if err != nil {
		return err
	}
	if n, err := changed.RowsAffected(); err != nil || n != 1 {
		return err // A durable cancellation wins against a late response.
	}
	if status == "answered" {
		if _, err = appendTurn(tx, r, "answer", result.Answer, id, turn, ""); err != nil {
			return err
		}
	}
	return tx.Commit()
}
