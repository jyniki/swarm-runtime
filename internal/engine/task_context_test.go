package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkerContextRecoveredFromPinnedInputs(t *testing.T) {
	c, _ := fixture(t)
	c.Actions["long"] = []string{"sh", "-c", `printf '%02200d' 0`}
	en, err := engine(c)
	must(t, err)
	defer func() { en.store.close() }()
	leaf := task("leaf", "noop")
	leaf.Depends = []string{"middle"}
	middle := task("middle", "noop")
	middle.Depends = []string{"root"}
	r, err := en.create(t.Context(), makeRun(task("root", "long"), middle, leaf, task("other", "noop")), uid())
	must(t, err)
	for range 3 {
		en.mu.Lock()
		err = en.step(r)
		en.mu.Unlock()
		must(t, err)
		en.wg.Wait()
		r, err = en.store.get(r.ID)
		must(t, err)
	}
	a := r.latest("leaf")
	if a == nil || a.Status != "done" {
		t.Fatal("no completed leaf", r.State, r.Reason)
	}
	dir := attemptDir(r, a)
	p := filepath.Join(dir, "receipt.json")
	data, err := os.ReadFile(p)
	must(t, err)
	original := jsonBytes(r)
	for _, change := range []string{"same", "sibling", "report suffix", "instruction", "task", "base", "attempt", "epoch", "receipt", "missing", "completed drift", "message", "message cancel"} {
		t.Run(change, func(t *testing.T) {
			var snapshot Run
			must(t, json.Unmarshal(original, &snapshot))
			r := &snapshot
			a := r.latest("leaf")
			must(t, atomicFile(p, data))
			var row map[string]any
			must(t, json.Unmarshal(data, &row))
			if hash, _ := row["context_sha256"].(string); change == "same" && len(hash) != 64 {
				t.Error("receipt missing pinned context")
			}
			switch change {
			case "completed drift":
				r.latest("root").Result.Text = "drift"
				en.mu.Lock()
				err = en.step(r)
				en.mu.Unlock()
				must(t, err)
				en.wg.Wait()
				if len(r.Attempts) != 4 || r.State != "blocked" {
					t.Error("integrated a stale worker result")
				}
				return
			case "message", "message cancel":
				r.State = "revising"
				r.RevisionPending = true
				r.Epoch++
				r.Instructions = append(r.Instructions, "new task")
				if change == "message cancel" {
					r.CancelRequested = true
					r.State = "cancelling"
					r.Epoch++
				}
			case "sibling":
				r.latest("other").Result.Text = "unrelated"
			case "report suffix":
				r.latest("root").Result.Text += "tail"
			case "instruction":
				r.Instructions = []string{"changed"}
			case "task":
				r.Tasks[2].Acceptance = "changed"
			case "base":
				r.Request.Base = strings.Repeat("b", 40)
			case "attempt":
				r.latest("middle").ID = uid()
			case "epoch":
				r.latest("middle").Epoch++
			case "receipt":
				row["context_sha256"] = strings.Repeat("a", 64)
				must(t, atomicFile(p, jsonBytes(row)))
			case "missing":
				delete(row, "context_sha256")
				must(t, atomicFile(p, jsonBytes(row)))
			}
			a.Status = "running"
			a.Result = Result{}
			a.Ended = ""
			must(t, en.store.record(r, "fixture", nil))
			en.store.close()
			en, err = engine(c)
			must(t, err)
			r, err = en.store.get(r.ID)
			must(t, err)
			got := r.latest("leaf").Status
			if strings.HasPrefix(change, "message") {
				if got == "unknown" || r.State == "blocked" || change == "message cancel" && got != "cancelled" {
					t.Fatal("failed to drain", got, r.Reason)
				}
			} else if change == "same" || change == "sibling" {
				if got != "done" {
					t.Fatal(r.Reason)
				}
			} else if got != "unknown" || r.State != "blocked" {
				t.Fatalf("changed inputs accepted: %s, %s", got, r.State)
			}
			if len(r.Attempts) != 4 {
				t.Fatal("worker dispatched again")
			}
		})
	}
}

func TestWorkerContextParityAndIsolation(t *testing.T) {
	c, _ := fixture(t)
	en, err := engine(c)
	must(t, err)
	defer en.store.close()
	work := task("leaf", "noop")
	work.Depends = []string{"right", "left"}
	r, err := en.create(t.Context(), makeRun(task("left", "noop"), task("right", "noop"), task("unrelated", "noop"), work), uid())
	must(t, err)
	r.Instructions = []string{"keep files clean"}
	for _, id := range []string{"left", "right", "unrelated"} {
		r.Attempts = append(r.Attempts, &Attempt{ID: uid(), Revision: r.Revision, Epoch: r.Epoch, Task: id, Node: "local", Status: "done", Kind: "worker", Result: Result{Passed: true, Text: id + " report"}})
	}
	a := &Attempt{ID: uid(), Task: "leaf", Node: "local", Epoch: r.Epoch, Revision: r.Revision, Kind: "worker"}
	local, err := r.workerInput(work, a)
	must(t, err)
	a.Node = "peer"
	other, err := r.workerInput(work, a)
	must(t, err)
	if local.hash != other.hash || len(other.evidence) != 2 || !strings.Contains(other.evidence[0], r.latest("right").ID) || !strings.Contains(other.evidence[1], "left report") || strings.Contains(strings.Join(other.evidence, " "), "unrelated") {
		t.Fatal("wrong order or unrelated inputs", other)
	}
	a.ContextHash = other.hash
	job := dispatch{Task: work, Previous: other.evidence, Instructions: other.instructions}
	must(t, r.verifyWorkerInput(a, &job))
	job.Previous[1] = "stale"
	if r.verifyWorkerInput(a, &job) == nil {
		t.Fatal("tampered dispatch accepted")
	}
	job.Previous = local.evidence
	job.Task.Write = []string{"extra"}
	if r.verifyWorkerInput(a, &job) == nil {
		t.Fatal("changed write scope accepted")
	}
	job.Task = work
	job.Instructions = []string{"replaced"}
	if r.verifyWorkerInput(a, &job) == nil {
		t.Fatal("changed instructions accepted")
	}
}

func TestWorkerContextDrainsUnknownBeforeReplanning(t *testing.T) {
	for _, first := range []bool{true, false} {
		for _, cancel := range []bool{false, true} {
			t.Run(fmt.Sprintf("unknown-first=%t/cancel=%t", first, cancel), func(t *testing.T) {
				c, q := goalDemo(t)
				c.Nodes["peer"] = Node{Host: "offline", Projects: []string{"sample"}, Slots: 1}
				en, err := engine(c)
				must(t, err)
				defer func() { en.store.close() }()
				r, err := en.create(t.Context(), q, uid())
				must(t, err)
				r.Request.Commander = "codex"
				r.State = "running"
				r.Tasks = []Task{task("a", "noop"), task("b", "noop")}
				var remoteID string
				for i, task := range r.Tasks {
					a := &Attempt{ID: uid(), Task: task.ID, Kind: "worker", Node: "local", Revision: r.Revision, Epoch: r.Epoch, Status: "running", Started: now()}
					isRemote := (i == 0) == first
					if isRemote {
						a.Node = "peer"
						remoteID = a.ID
					}
					input, err := r.workerInput(task, a)
					must(t, err)
					a.ContextHash = input.hash
					r.Attempts = append(r.Attempts, a)
					dir := attemptDir(r, a)
					must(t, os.MkdirAll(dir, 0700))
					if isRemote {
						job := dispatch{Protocol: Protocol, Version: Version, Instance: uid(), CommanderAdapter: "codex", WorkerAdapter: "jcode", ProviderProfile: "native", ID: a.ID, Run: r.ID, Project: r.Request.Project, Base: r.Request.Base, Origin: r.Origin, Task: task}
						raw := jsonBytes(job)
						must(t, atomicFile(filepath.Join(dir, "dispatch.json"), raw))
						stub := t.TempDir()
						t.Setenv("PATH", stub+":/usr/bin:/bin")
						reply := jsonBytes(receipt{Protocol: Protocol, ID: a.ID, Fingerprint: digest(raw), Result: Result{Engine: "git", Passed: true}})
						must(t, os.WriteFile(filepath.Join(stub, "ssh"), []byte("#!/bin/sh\nfor op do :; done\n[ \"$op\" = node-receipt ] || exit 1\nprintf '%s' '"+string(reply)+"'\n"), 0700))
					} else {
						saved := *a
						saved.Ended = now()
						saved.Status = "done"
						saved.Result.Engine = "git"
						saved.Result.Passed = true
						must(t, atomicFile(filepath.Join(dir, "receipt.json"), jsonBytes(saved)))
					}
				}
				must(t, en.store.record(r, "attempt.started", r.Attempts))
				r, err = en.command(r.ID, Command{Op: "message", Epoch: r.Epoch, Revision: r.Revision, Value: "new requirement"}, uid())
				must(t, err)
				if cancel {
					r, err = en.command(r.ID, Command{Op: "cancel", Epoch: r.Epoch, Revision: r.Revision}, uid())
					must(t, err)
				}
				en.store.close()
				en, err = engine(c)
				must(t, err)
				r, err = en.store.get(r.ID)
				must(t, err)
				for _, a := range r.Attempts {
					if (a.Status == "unknown") != (a.ID == remoteID) {
						t.Fatalf("invalid outcome %s %s", a.Node, a.Status)
					}
				}
				r, err = en.command(r.ID, Command{Op: "recover", Epoch: r.Epoch, Revision: r.Revision, Task: remoteID}, uid())
				must(t, err)
				if cancel {
					if r.State != "cancelling" {
						t.Fatal("cancellation lost")
					}
				} else if r.State != "revising" {
					t.Fatal("lost pending revision", r.State)
				}
				must(t, en.step(r))
				if len(r.Attempts) != 2 || cancel && r.State != "cancelled" || !cancel && (r.Phase != "plan" || r.Revision != 2 || len(r.Tasks) != 0) {
					t.Fatal("unexpected dispatch", r.State, r.Phase)
				}
			})
		}
	}
}
