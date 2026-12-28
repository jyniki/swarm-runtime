package store

import "errors"

type Question struct {
	RunID, Fingerprint, Status    string
	Epoch, Revision, GoalRevision int
	Payload                       []byte
}

func (s *Database) InterruptQuestions(payload []byte) error {
	_, err := s.conn.Exec(`UPDATE questions SET status='unknown',result=? WHERE status='running'`, payload)
	return err
}
func (s *Database) MarkUnknown(id string, payload []byte) error {
	_, err := s.conn.Exec(`UPDATE questions SET status='unknown',result=? WHERE id=? AND status='running'`, payload, id)
	return err
}
func (s *Database) QuestionAvailable(goal, run string, cursor int64) bool {
	var allowed bool
	err := s.conn.QueryRow(`SELECT EXISTS(SELECT 1 FROM goals WHERE id=? AND run=?)
 AND NOT EXISTS(SELECT 1 FROM events WHERE run=? AND seq>?)
 AND NOT EXISTS(SELECT 1 FROM questions WHERE goal=? AND status IN ('running','unknown'))`, goal, run, run, cursor, goal).Scan(&allowed)
	return err == nil && allowed
}
func (s *Database) Question(id, owner string) (Question, error) {
	var q Question
	err := s.conn.QueryRow(`SELECT run,epoch,revision,goal_revision,status,result,fingerprint FROM questions WHERE id=? AND owner=?`, id, owner).Scan(&q.RunID, &q.Epoch, &q.Revision, &q.GoalRevision, &q.Status, &q.Payload, &q.Fingerprint)
	return q, err
}
func (t *Tx) bindQuestionKey(key, id, op string) error {
	result, err := t.tx.Exec(`INSERT INTO question_keys(key,question,op) SELECT ?,?,? WHERE NOT EXISTS (SELECT 1 FROM commands WHERE key=?)`, key, id, op, key)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("question key unavailable")
	}
	return nil
}
func (t *Tx) StartQuestion(key, id, owner, goal string, q Question) error {
	if err := t.bindQuestionKey(key, id, "ask"); err != nil {
		return err
	}
	_, err := t.tx.Exec(`INSERT INTO questions VALUES(?,?,?,?,?,?,?,?,'running',?)`, id, owner, q.RunID, goal, q.Fingerprint, q.Epoch, q.Revision, q.GoalRevision, q.Payload)
	return err
}
func (s *Database) Cancellation(key string) (string, error) {
	var id string
	err := s.conn.QueryRow(`SELECT question FROM question_keys WHERE key=? AND op='cancel'`, key).Scan(&id)
	return id, err
}
func (s *Database) CancelQuestion(key, id string) error {
	t, err := s.BeginWrite()
	if err != nil {
		return err
	}
	defer t.Rollback()
	if err = t.bindQuestionKey(key, id, "cancel"); err != nil {
		return err
	}
	result, err := t.tx.Exec(`UPDATE questions SET status='cancelled' WHERE id=? AND status='running'`, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("question is not running")
	}
	return t.Commit()
}
func (t *Tx) FinishQuestion(id, status string, payload []byte) (bool, error) {
	result, err := t.tx.Exec(`UPDATE questions SET status=?,result=? WHERE id=? AND status='running'`, status, payload, id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}
