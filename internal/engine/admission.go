package engine

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"time"
)

// A scope represents one operation that cannot safely be performed twice in
// parallel. Durable replay remains the authority, even across process restarts.
type pendingProbe struct {
	key, fingerprint string
	done             chan struct{}
	err              error
}

// Called and returned with en.mu held. Only the blocking work and waits are
// unlocked. Closing done before the caller commits is safe: followers cannot
// inspect the commit until the leader releases the same mutex.
func (en *Engine) probeLocked(ctx context.Context, scope, key, fp string, probe func(context.Context) error) (*Run, error) {
	if en.stop {
		return nil, errors.New("coordinator stopping")
	}
	if prev := en.probes[scope]; prev != nil {
		if prev.key != key || prev.fingerprint != fp {
			return nil, errors.New("conflicting verification in progress")
		}
		en.mu.Unlock()
		select {
		case <-ctx.Done():
			en.mu.Lock()
			return nil, ctx.Err()
		case <-prev.done:
			en.mu.Lock()
		}
		if prior, err := en.store.replay(key, fp); prior != nil || err != nil {
			return prior, err
		}
		if prev.err != nil {
			return nil, prev.err
		}
		return nil, errors.New("verification not committed; retry with the same key")
	}
	pending := &pendingProbe{key: key, fingerprint: fp, done: make(chan struct{})}
	en.probes[scope] = pending
	en.wg.Add(1)
	defer en.wg.Done()
	defer func() { delete(en.probes, scope); close(pending.done) }()
	pending.err = func() error {
		en.mu.Unlock()
		defer en.mu.Lock()
		child, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return probe(child)
	}()
	if pending.err != nil {
		return nil, pending.err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if en.stop {
		return nil, errors.New("coordinator stopping")
	}
	return en.store.replay(key, fp)
}

func (en *Engine) create(ctx context.Context, q Request, key string) (*Run, error) {
	en.mu.Lock()
	defer en.mu.Unlock()
	return en.createLocked(ctx, q, key, nil)
}
func (en *Engine) createLocked(ctx context.Context, q Request, key string, binding *sessionBinding) (*Run, error) {
	fp := digest(jsonBytes(q))
	if prior, e := en.store.replay(key, fp); prior != nil || e != nil {
		return prior, e
	}
	q.Checks = slices.Clone(q.Checks)
	if q.Commander == "" {
		q.Commander = en.c.Commander
	}
	if q.Mode == "" {
		q.Mode = "auto"
	}
	if !one(q.Mode, "local", "remote", "hybrid", "auto") || !one(q.Commander, "codex", "manual") || q.Goal == "" || len(q.Goal) > 20000 {
		return nil, errors.New("invalid goal, mode or commander")
	}
	if err := validateContext(q.Context); err != nil {
		return nil, err
	}
	if q.Commander == "manual" && len(q.Tasks) == 0 {
		return nil, errors.New("manual commander requires explicit tasks")
	}
	for _, check := range en.c.DefaultChecks[q.Project] {
		if !one(check, q.Checks...) {
			q.Checks = append(q.Checks, check)
		}
	}
	if en.c.RequireChecks && len(q.Checks) == 0 && (q.Policy == nil || q.Policy.Autonomy != "L0") {
		return nil, errors.New("verification required: configure project_checks or pass --checks")
	}
	for _, check := range q.Checks {
		if len(en.c.Checks[check]) == 0 {
			return nil, errors.New("unregistered verification check: " + check)
		}
	}
	if len(q.Tasks) > 0 {
		if e := validatePlan(en.c, q, q.Tasks, false); e != nil {
			return nil, e
		}
	}
	var path, source, policy string
	prior, e := en.probeLocked(ctx, "create:"+key, key, fp, func(probe context.Context) error {
		// Only the leader runs Git. Bound concurrent lookups independently of workers.
		select {
		case en.admission <- struct{}{}:
			defer func() { <-en.admission }()
		case <-probe.Done():
			return probe.Err()
		}
		var err error
		path, err = resolve(probe, en.c, q.Project)
		if err != nil {
			return err
		}
		q.Base, err = verifyBase(probe, path, q.Base)
		if err != nil {
			return err
		}
		source = origin(probe, path)
		if strings.HasPrefix(key, "scoped:") || strings.HasPrefix(key, "orca:") {
			grant := en.c.grant(q.Source, q.Project)
			if grant == nil || grant.Client != q.Source || !grant.Control || grant.Project != q.Project || grant.Base != q.Base || grant.Root != path || grant.Origin != source {
				return errors.New("project grant changed during admission")
			}
		}
		if needsModels(q) {
			routes, err := checkRoutes(probe, en.c)
			if err != nil {
				return err
			}
			policy = routes.Fingerprint
		}
		return probe.Err()
	})
	if prior != nil || e != nil {
		return prior, e
	}
	if binding != nil {
		// A concurrent attach/use must not be overwritten by an earlier start.
		if binding.op == "start" {
			active, err := en.store.db.SessionRun(q.Reference)
			if err != nil {
				return nil, err
			}
			if active != "" {
				return nil, errors.New("session changed while resolving project; query status")
			}
		} else {
			_, other, err := en.store.db.SessionAction(q.Reference, binding.event)
			if err != nil {
				return nil, err
			}
			if other != "" {
				return nil, errors.New("event replay with changed action")
			}
		}
	}
	r := &Run{ModelPolicy: policy, ID: uid(), Created: now(), Path: path, Origin: source, Request: q, State: "queued", Epoch: 1, Revision: 1, Phase: "plan", Tasks: q.Tasks, Selections: map[string]string{}, Deadline: runDeadline(en.c.MaxSeconds)}
	if policy != "" {
		r.WorkerModel = en.c.Providers.WorkerModel
		r.WorkerProtocol = en.c.Providers.WorkerProtocol
	}
	if len(r.Tasks) > 0 {
		r.Phase = "execute"
	}
	if e = initGoal(r, en.c); e != nil {
		return nil, e
	}
	if e = os.MkdirAll(runDir(r.ID), 0700); e != nil {
		return nil, e
	}
	e = en.store.save(r, "created", map[string]any{"base": q.Base, "source": q.Source}, change{key: key, fingerprint: fp, source: q.Source, ref: q.Reference, binding: binding})
	if e != nil {
		_ = os.Remove(runDir(r.ID))
		return nil, e
	}
	en.notify()
	return r, nil
}
