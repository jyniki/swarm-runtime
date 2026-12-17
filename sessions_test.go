package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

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
		if id != "" && id != v.ID {
			t.Fatal("concurrent submissions duplicated run")
		}
		id = v.ID
	}
	ids, err := en.store.ids(false)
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
	if v.ID != id {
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
