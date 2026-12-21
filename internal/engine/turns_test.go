package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jyniki/swarm-runtime/internal/auth"
	"github.com/jyniki/swarm-runtime/internal/store"
	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

// No engine loop or external model. Advance exactly the revising -> queued
// transition; production HTTP handlers, command processing and SQLite are real.
func TestOriginalReceiptAfterRestart(t *testing.T) {
	c, req := goalDemo(t)
	req.Source = "studio"
	c.Instance = auth.Instance("test-local-token")
	token := uid() + uid()
	g := inboxGrant(t, c)
	g.Digest = digest([]byte(token))
	c.Grants = []Grant{g}
	en, err := engine(c)
	must(t, err)
	defer func() { en.store.close() }()
	r, err := en.create(t.Context(), req, g.key("create"))
	must(t, err)
	r.Request.Commander = "codex"
	must(t, en.store.record(r, "fixture", nil))
	request := func(path, key string, cmd *Command, want int) []byte {
		t.Helper()
		method := "GET"
		if cmd != nil {
			method = "POST"
		}
		q := httptest.NewRequest(method, "/v1/"+path, bytes.NewReader(jsonBytes(cmd)))
		q.Header.Set("Authorization", "Bearer "+token)
		auth.SetProtocol(q, c.Instance)
		q.Header.Set("Idempotency-Key", key)
		q.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		en.api("test-local-token").ServeHTTP(w, q)
		if w.Code != want {
			t.Fatalf("%s: %d (wanted %d): %s", path, w.Code, want, w.Body.String())
		}
		return w.Body.Bytes()
	}
	path := "runs/" + r.ID + "/commands"
	a := Command{Op: "message", Value: "先规范化倒序输入", Epoch: r.Epoch, Revision: r.Revision}
	request(path, "change-a", &a, 200) // discard the response
	r, err = en.store.get(r.ID)
	must(t, err)
	if r.State != "revising" {
		t.Fatal(r.State)
	}
	must(t, en.step(r))
	b := Command{Op: "message", Value: "再覆盖空区间", Epoch: r.Epoch, Revision: r.Revision}
	request(path, "change-b", &b, 200)
	en.store.close()
	must(t, store.Validate(home(), c.Instance))
	en, err = engine(c)
	must(t, err)
	var result struct {
		Receipt protocol.Receipt
		Goal    GoalState
	}
	must(t, json.Unmarshal(request("receipts/change-a", "", nil, 200), &result))
	if result.Goal.Revision != 3 || result.Receipt.AppliedRevision != 2 || result.Receipt.OperationID != "change-a" || result.Receipt.Epoch != a.Epoch+1 {
		t.Fatal(result.Receipt)
	}
	request(path, "change-a", &a, 200)
	request(path, "change-a", &b, 409)
	stale := a
	stale.Epoch++
	request(path, "change-a", &stale, 409)
	page, err := en.store.turns(r.ID, 0, 0)
	must(t, err)
	if len(page.Items) != 3 || page.Items[1].ID != result.Receipt.TurnID || page.Items[1].GoalRevision != 1 || page.Items[1].Text != a.Value || page.Items[2].GoalRevision != 2 || page.Items[2].OperationID != "change-b" || bytes.Contains(jsonBytes(page), []byte(g.Digest)) {
		t.Fatal("misattributed receipt or duplicate turn")
	}
	t.Logf("Run %s: A v1→v2; B v2→v3; restored A v%d, current v%d", r.ID, result.Receipt.AppliedRevision, result.Goal.Revision)
	if studio := os.Getenv("SWARM_TEST_STUDIO"); studio != "" {
		en.coordinator = coordinatorBoot{Owner: "local", Generation: 1, BootID: uid()}
		srv := httptest.NewServer(en.api("test-local-token"))
		defer srv.Close()
		desc := object{"address": strings.TrimPrefix(srv.URL, "http://"), "protocol": Protocol, "client": "studio", "token": token, "instance": c.Instance}
		must(t, os.WriteFile(filepath.Join(home(), "studio.json"), jsonBytes(desc), 0600))
		cmd := exec.CommandContext(t.Context(), "swift", "test", "--filter", "OriginalReceiptTests")
		cmd.Dir = studio
		cmd.Env = append(os.Environ(), "SWARM_TEST_TURN_RUN="+r.ID)
		out, e := cmd.CombinedOutput()
		if e != nil || !bytes.Contains(out, []byte("STUDIO_ORIGINAL_RECEIPT_OK")) {
			t.Fatalf("Studio: %v: %s", e, out)
		}
		t.Log("Studio reconnected over loopback and verified original receipt")
	}
}

func TestStableTurnWatermark(t *testing.T) {
	c, q := goalDemo(t)
	en, err := engine(c)
	must(t, err)
	defer en.store.close()
	r, err := en.create(t.Context(), q, "create")
	must(t, err)
	tx, err := en.store.db.BeginWrite()
	must(t, err)
	defer tx.Rollback()
	for i := 1; i < 300; i++ {
		_, err = appendTurn(tx, r, []string{"message", "summary", "decision"}[i%3], fmt.Sprint(i), "", "", "")
		must(t, err)
	}
	must(t, tx.Commit())
	page, err := en.store.turns(r.ID, 0, 0)
	must(t, err)
	through := page.Through
	q.Policy.GoalID = ""
	other, err := en.create(t.Context(), q, "other")
	must(t, err)
	foreign, err := en.store.turns(other.ID, 0, 0)
	must(t, err)
	tx, err = en.store.db.BeginWrite()
	must(t, err)
	defer tx.Rollback()
	_, err = appendTurn(tx, r, "summary", "later", "", "", "")
	must(t, err)
	must(t, tx.Commit())
	seen := map[string]bool{}
	var last int64
	for {
		if page.Through != through || len(page.Items) != 100 {
			t.Fatal("moving watermark")
		}
		for _, item := range page.Items {
			if item.Seq <= last || seen[item.ID] || item.Text == "later" {
				t.Fatal("unstable pagination")
			}
			seen[item.ID] = true
			last = item.Seq
		}
		if page.NextAfter == 0 {
			break
		}
		page, err = en.store.turns(r.ID, page.NextAfter, through)
		must(t, err)
	}
	if len(seen) != 300 {
		t.Fatal(len(seen))
	}
	page, err = en.store.turns(r.ID, through, 0)
	must(t, err)
	if len(page.Items) != 1 || page.Items[0].Text != "later" {
		t.Fatal(page)
	}
	for _, p := range [][2]int64{{foreign.Through, 0}, {0, foreign.Through}, {page.Through, through}, {-1, 0}} {
		if _, err := en.store.turns(r.ID, p[0], p[1]); err == nil {
			t.Fatal("bad cursor accepted", p)
		}
	}
}
