package recovery

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var ErrUnknown = errors.New("remote outcome unknown")

const heartbeatPeriod = 3 * time.Second
const LeaseTTL = 15 * time.Second

type Lease struct {
	Run      string    `json:"run"`
	ID       string    `json:"attempt"`
	Node     string    `json:"node"`
	Epoch    int       `json:"epoch"`
	Revision int       `json:"revision"`
	PID      int       `json:"coordinator_pid"`
	Beat     time.Time `json:"heartbeat"`
	Expires  time.Time `json:"lease_until"`
	Deadline time.Time `json:"deadline"`
	Closed   bool      `json:"closed"`
}

func (l *Lease) write(save func(Lease) error, closing bool) error {
	l.Closed = closing
	l.Beat = time.Now().UTC()
	l.Expires = l.Beat.Add(LeaseTTL)
	if l.Deadline.Before(l.Expires) {
		l.Expires = l.Deadline
	}
	if closing {
		l.Expires = l.Beat
	}
	return save(*l)
}

// Lease files attest the local coordinator's continued ownership of a worker,
// not remote execution progress. No stale or missing lease authorizes replay.
func Supervise(cancel context.CancelFunc, lease Lease, save func(Lease) error, fn func() error) error {
	if err := lease.write(save, false); err != nil {
		return fmt.Errorf("lease acquisition failed before dispatch: %w", err)
	}
	stop := make(chan struct{})
	heartbeat := make(chan error, 1)
	go func() {
		t := time.NewTicker(heartbeatPeriod)
		defer t.Stop()
		for {
			select {
			case <-stop:
				heartbeat <- nil
				return
			case <-t.C:
				if err := lease.write(save, false); err != nil {
					cancel()
					heartbeat <- fmt.Errorf("lease renewal failed: %w", err)
					return
				}
			}
		}
	}()
	err := fn()
	close(stop)
	if renewal := <-heartbeat; renewal != nil {
		err = errors.Join(err, renewal, ErrUnknown)
	}
	if e := lease.write(save, true); e != nil {
		err = errors.Join(err, e, ErrUnknown)
	}
	return err
}
