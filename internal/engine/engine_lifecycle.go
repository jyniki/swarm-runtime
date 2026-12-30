package engine

import (
	"log"
	"slices"
	"time"
)

func validRunSeconds(seconds int) bool {
	last := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
	return seconds >= 0 && int64(seconds) <= last.Unix()-time.Now().Unix()
}

func runDeadline(seconds int) int64 {
	if seconds == 0 {
		return 0
	}
	return time.Now().Unix() + int64(seconds)
}

func (r *Run) expired() bool {
	if r.Deadline == 0 {
		return r.Goal != nil && r.Goal.Budget.MaxSeconds != 0
	}
	return time.Now().Unix() >= r.Deadline
}

func (r *Run) deadlineWithin(timeout time.Duration) time.Time {
	end := time.Now().Add(timeout)
	if r.Deadline != 0 && r.Deadline <= end.Unix() {
		return time.Unix(r.Deadline, 0)
	}
	return end
}
func (en *Engine) finish(id string, x *Attempt) {
	en.mu.Lock()
	defer en.mu.Unlock()
	defer en.notify()
	delete(en.live, x.ID)
	r, e := en.store.get(id)
	if e != nil {
		en.unrecorded[id] = true
		log.Print(e)
		return
	}
	for i, a := range r.Attempts {
		if a.ID == x.ID && a.Status == "running" {
			r.Attempts[i] = x
			applyReceipt(r, x)
			r.Requests = countRequests(id)
			if e = en.store.record(r, "attempt."+x.Status, x); e != nil {
				en.unrecorded[id] = true
				log.Print(e)
			}
			return
		}
	}
}
func (r *Run) hasUnknown() bool {
	return slices.ContainsFunc(r.Attempts, func(a *Attempt) bool { return a.Status == "unknown" })
}
