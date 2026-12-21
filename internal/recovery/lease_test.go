package recovery

import (
	"errors"
	"testing"
	"time"
)

func TestLeaseFailuresFenceExecution(t *testing.T) {
	for _, failAt := range []int{1, 2} {
		var writes, runs int
		deadline := time.Now().Add(time.Second)
		failed := errors.New("write failed")
		err := Supervise(func() { t.Error("unexpected cancellation") }, Lease{Deadline: deadline}, func(l Lease) error {
			writes++
			if l.Closed != (writes == 2) || l.Expires.After(deadline) || l.Closed && l.Expires != l.Beat {
				t.Error(l)
			}
			if writes == failAt {
				return failed
			}
			return nil
		}, func() error { runs++; return nil })
		if runs != failAt-1 || !errors.Is(err, failed) || errors.Is(err, ErrUnknown) != (runs > 0) {
			t.Fatalf("failed write %d: %d executions, %v", failAt, runs, err)
		}
	}
}
