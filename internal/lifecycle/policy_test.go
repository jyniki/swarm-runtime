package lifecycle

import "testing"

func TestReceiptPrecedence(t *testing.T) {
	run := Run{State: "running", Epoch: 2, Revision: 4, Goal: true}
	for _, tc := range []struct {
		state, status, kind string
		epoch, revision     int
		want                Disposition
	}{
		{"cancelling", "unknown", "worker", 1, 3, Unresolved},
		{"cancelling", "done", "worker", 1, 3, Cancelled},
		{"running", "done", "worker", 1, 4, Superseded},
		{"running", "done", "review", 2, 3, Superseded},
		{"running", "failed", "worker", 2, 4, Failed},
		{"running", "done", "integration", 2, 4, Apply},
		{"running", "invalid", "worker", 2, 4, Unresolved},
	} {
		run.State = tc.state
		if got := run.Receipt(tc.kind, tc.status, tc.epoch, tc.revision); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}

func TestUnknownEffectsFenceCommand(t *testing.T) {
	r := Run{State: "blocked", Epoch: 2, Revision: 4, Goal: true, Unknown: true}
	for _, op := range []string{"pause", "message", "resume", "retry", "accept"} {
		if r.Allow(op, 2, 4) == nil {
			t.Error(op)
		}
	}
	for _, op := range []string{"recover", "bind", "decide", "cancel", "reconcile"} {
		if err := r.Allow(op, 2, 4); err != nil {
			t.Error(op, err)
		}
	}
	r.CancelRequested = true
	if r.Allow("decide", 2, 4) == nil || r.Allow("recover", 1, 4) == nil || r.Allow("recover", 2, 4) != nil {
		t.Fatal("incorrect cancellation fence")
	}
}

func TestDrainDoesNotHideOutstandingWork(t *testing.T) {
	for _, tc := range []struct {
		state            string
		working, unknown bool
		want             string
	}{
		{"pausing", true, false, ""},
		{"pausing", false, false, "paused"},
		{"cancelling", true, true, ""},
		{"cancelling", false, true, "blocked"},
		{"cancelling", false, false, "cancelled"},
	} {
		r := Run{State: tc.state, Unknown: tc.unknown}
		if state, _, handled := r.Drain(tc.working); !handled || state != tc.want {
			t.Fatalf("%+v: got %q", tc, state)
		}
	}
}
