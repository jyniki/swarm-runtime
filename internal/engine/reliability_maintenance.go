package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/jyniki/swarm-runtime/internal/recovery"
)

const admissionPrefix = "disk admission: "

type inspection struct {
	Run         string          `json:"run"`
	ID          string          `json:"attempt"`
	Kind        string          `json:"kind"`
	Node        string          `json:"node"`
	Status      string          `json:"status"`
	Lease       string          `json:"lease_state"`
	Pulse       *recovery.Lease `json:"lease,omitempty"`
	Workspace   string          `json:"workspace,omitempty"`
	Disposition string          `json:"disposition,omitempty"`
	Bytes       int64           `json:"logical_bytes,omitempty"`
}
type maintenanceReport struct {
	Mode      string       `json:"mode"`
	ReadOnly  bool         `json:"read_only"`
	Integrity string       `json:"sqlite_quick_check,omitempty"`
	Available int64        `json:"free_bytes"`
	Attempts  []inspection `json:"attempts"`
	Runs      int          `json:"runs"`
	Unknown   int          `json:"unknown"`
	Unhealthy int          `json:"unhealthy_leases"`
	Untracked []string     `json:"untracked_run_directories,omitempty"`
}

func freeBytes(p string) (int64, error) {
	var s syscall.Statfs_t
	if e := syscall.Statfs(p, &s); e != nil {
		return 0, e
	}
	return int64(s.Bavail) * int64(s.Bsize), nil
}
func leaseStatus(r *Run, a *Attempt, at time.Time) (string, *recovery.Lease) {
	var v recovery.Lease
	b, e := os.ReadFile(filepath.Join(attemptDir(r, a), "lease.json"))
	if os.IsNotExist(e) {
		return "missing", nil
	}
	if e != nil || decode(b, &v) != nil || v.Run != r.ID || v.ID != a.ID || v.Node != a.Node || v.Revision != a.Revision || v.Epoch != a.Epoch || v.PID < 1 || v.Beat.After(at.Add(time.Second)) || (!v.Closed && v.Expires.After(v.Deadline)) || v.Expires.After(v.Beat.Add(recovery.LeaseTTL)) {
		return "invalid", nil
	}
	if v.Closed {
		return "closed", &v
	}
	if !at.Before(v.Expires) {
		return "expired", &v
	}
	if e = syscall.Kill(v.PID, 0); errors.Is(e, syscall.ESRCH) {
		return "owner-gone", &v
	}
	return "live", &v
}

func inspectAttempt(ctx context.Context, c Config, r *Run, a *Attempt, preview bool) (inspection, error) {
	state, pulse := leaseStatus(r, a, time.Now())
	v := inspection{Run: r.ID, ID: a.ID, Kind: a.Kind, Node: a.Node, Status: a.Status, Lease: state, Pulse: pulse}
	if !preview {
		return v, nil
	}
	v.Disposition = "retain-ledger"
	if !safeID.MatchString(r.Request.Project) || !safeID.MatchString(a.ID) {
		return v, errors.New("invalid workspace coordinates")
	}
	if a.Node != "local" {
		v.Disposition = "retain-remote"
		return v, nil
	}
	root := expand(c.Worktrees)
	dir := filepath.Join(root, "swarm-"+a.ID, r.Request.Project)
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	v.Workspace = dir
	if r.working() || a.Status == "unknown" || state == "live" || state == "expired" || state == "owner-gone" {
		v.Disposition = "protect-in-flight-or-unknown"
		return v, nil
	}
	if r.Delivery == dir || a.Kind == "integration" {
		v.Disposition = "protect-delivery"
		return v, nil
	}
	if state != "closed" || a.Kind != "worker" || a.Status != "done" || !info.IsDir() || !filepath.IsAbs(dir) {
		v.Disposition = "retain-for-inspection"
		return v, nil
	}
	real, e := filepath.EvalSymlinks(dir)
	if e != nil || real != dir {
		v.Disposition = "protect-indirect-path"
		return v, nil
	}
	if e = checkProject(ctx, c, r); e != nil {
		v.Disposition = "protect-unverified-project"
		return v, nil
	}
	// Collect read-only evidence only; never run user hooks or follow ignored files.
	head, e := g(ctx, dir, "rev-parse", "HEAD")
	if e != nil || head != r.Request.Base {
		v.Disposition = "protect-modified"
		return v, nil
	}
	src, e := g(ctx, r.Path, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if e != nil {
		v.Disposition = "protect-unverified-project"
		return v, nil
	}
	common, e := g(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if e != nil || src != common {
		v.Disposition = "protect-foreign-worktree"
		return v, nil
	}
	dirty, e := g(ctx, dir, "--no-optional-locks", "status", "--porcelain=v1", "--ignored", "--untracked-files=all")
	if e != nil || dirty != "" {
		v.Disposition = "protect-modified"
		return v, nil
	}
	v.Disposition = "review-clean-worker"
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.Type().IsRegular() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			v.Bytes += info.Size()
		}
		return nil
	})
	return v, err
}
func inspectMaintenance(ctx context.Context, c Config, mode, filter string) (maintenanceReport, error) {
	report := maintenanceReport{Mode: mode, ReadOnly: true, Attempts: []inspection{}}
	var e error
	sqlite := url.URL{Scheme: "file", Path: filepath.Join(home(), "state.db"), RawQuery: "mode=ro&_pragma=busy_timeout%285000%29"}
	statePath := filepath.Join(home(), "state.db")
	if _, statErr := os.Stat(statePath); os.IsNotExist(statErr) {
		report.Integrity = "not_initialized"
		report.Available, e = freeBytes(home())
		return report, e
	} else if statErr != nil {
		return report, statErr
	}
	db, e := sql.Open("sqlite", sqlite.String())
	if e != nil {
		return report, e
	}
	defer db.Close()
	if mode == "doctor" {
		if e = db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&report.Integrity); e != nil {
			return report, e
		}
	}
	if report.Available, e = freeBytes(home()); e != nil {
		return report, e
	}
	rows, e := db.QueryContext(ctx, "SELECT id,body FROM runs WHERE ?='' OR id=? ORDER BY id", filter, filter)
	if e != nil {
		return report, e
	}
	defer rows.Close()
	var runs []Run
	known := map[string]bool{}
	for rows.Next() {
		var id string
		var b []byte
		var r Run
		if e = rows.Scan(&id, &b); e != nil {
			return report, e
		}
		if e = json.Unmarshal(b, &r); e != nil {
			return report, e
		}
		if id != r.ID || !safeID.MatchString(id) {
			return report, errors.New("invalid run identity")
		}
		known[id] = true
		runs = append(runs, r)
	}
	if e = rows.Err(); e != nil {
		return report, e
	}
	report.Runs = len(runs)
	if filter != "" && report.Runs != 1 {
		return report, errors.New("unknown run")
	}
	for i := range runs {
		r := &runs[i]
		for _, a := range r.Attempts {
			if a == nil || !safeID.MatchString(a.ID) {
				return report, errors.New("invalid attempt identity")
			}
			v, e := inspectAttempt(ctx, c, r, a, mode == "preview")
			if e != nil {
				return report, e
			}
			if a.Status == "unknown" {
				report.Unknown++
			}
			if a.Status == "running" && v.Lease != "live" {
				report.Unhealthy++
			}
			report.Attempts = append(report.Attempts, v)
		}
	}
	if mode == "preview" && filter == "" {
		dirs, e := os.ReadDir(filepath.Join(home(), "runs"))
		if e != nil && !os.IsNotExist(e) {
			return report, e
		}
		for _, d := range dirs {
			if d.IsDir() && !known[d.Name()] {
				report.Untracked = append(report.Untracked, d.Name())
			}
		}
	}
	return report, nil
}
func maintenance(ctx context.Context, args []string) error {
	mode := "preview"
	if len(args) > 0 && one(args[0], "preview", "leases", "doctor") {
		mode = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet("maintenance", flag.ContinueOnError)
	run := fs.String("run", "", "limit report to one Run ID")
	if e := fs.Parse(args); e != nil {
		return e
	}
	if fs.NArg() != 0 {
		return errors.New("maintenance [preview|leases|doctor] [--run ID] (read only)")
	}
	c, e := config()
	if e != nil {
		return e
	}
	report, e := inspectMaintenance(ctx, c, mode, *run)
	if e != nil {
		return e
	}
	printJSON(report)
	if mode == "doctor" && (report.Integrity != "ok" || report.Unhealthy > 0 || report.Unknown > 0) {
		return fmt.Errorf("reconciliation needed: SQLite %s, %d unknown, %d lease anomalies", report.Integrity, report.Unknown, report.Unhealthy)
	}
	return nil
}

// Admission only: a guardrail against scheduling new work on a full volume,
// not a filesystem quota. The in-flight command can still consume disk.
func diskAdmission(c Config) error {
	text := os.Getenv("SWARM_MIN_FREE_BYTES")
	if text == "" || text == "0" {
		return nil
	}
	minimum, e := strconv.ParseInt(text, 10, 64)
	if e != nil || minimum < 0 {
		return errors.New("invalid SWARM_MIN_FREE_BYTES")
	}
	for _, root := range []string{home(), expand(c.Worktrees)} {
		path := root
		for {
			n, err := freeBytes(path)
			if err == nil {
				if n < minimum {
					return fmt.Errorf("insufficient free space for %s: %d bytes < %d", root, n, minimum)
				}
				break
			}
			if !errors.Is(err, syscall.ENOENT) || path == filepath.Dir(path) {
				return err
			}
			path = filepath.Dir(path)
		}
	}
	return nil
}
