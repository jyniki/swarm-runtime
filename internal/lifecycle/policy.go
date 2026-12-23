package lifecycle

import "errors"

var (
	ErrStaleRevision          = errors.New("stale commander epoch or task revision")
	ErrUnsupportedGoalCommand = errors.New("unsupported goal command")
)

type Run struct {
	State                          string
	Epoch, Revision                int
	Goal, CancelRequested, Unknown bool
}

func (r Run) Allow(op string, epoch, revision int) error {
	if epoch != r.Epoch || revision != r.Revision {
		return ErrStaleRevision
	}
	if (r.State == "cancelled" || r.State == "cancelling") && op != "bind" {
		return errors.New("cancelled run")
	}
	reconciliation := op == "reconcile" || op == "recover" || op == "bind"
	if r.Goal {
		if r.State == "ready" && op != "accept" && op != "bind" && op != "message" {
			return errors.New("goal already delivered")
		}
		if r.CancelRequested && !reconciliation {
			return errors.New("goal cancellation in progress")
		}
		if op == "switch" || op == "approve" {
			return ErrUnsupportedGoalCommand
		}
	}
	if r.Unknown && !reconciliation && !(r.Goal && (op == "decide" || op == "cancel")) {
		return errors.New("resolve unknown outcome first")
	}
	return nil
}

type Disposition uint8

const (
	Unresolved Disposition = iota
	Cancelled
	Superseded
	Failed
	Apply
)

func (r Run) Receipt(kind, status string, epoch, revision int) Disposition {
	switch {
	case status != "done" && status != "failed":
		return Unresolved
	case r.CancelRequested || r.State == "cancelling":
		return Cancelled
	case revision != r.Revision || (r.Goal || kind != "worker") && epoch != r.Epoch:
		return Superseded
	case status == "failed":
		return Failed
	default:
		return Apply
	}
}

func (r Run) Drain(working bool) (state, reason string, handled bool) {
	switch r.State {
	case "pausing":
		if !working {
			return "paused", "", true
		}
	case "cancelling":
		if !working {
			if r.Unknown {
				return "blocked", "cancellation pending receipt reconciliation", true
			}
			return "cancelled", "", true
		}
	default:
		return "", "", false
	}
	return "", "", true
}
