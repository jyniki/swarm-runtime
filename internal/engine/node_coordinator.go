package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// The checkpoint fences two launches sharing one local, durable state root.
// It is not a distributed lock and must not be used with copied databases.
type coordinatorOwner struct {
	Protocol   string `json:"protocol"`
	Instance   string `json:"instance"`
	Owner      string `json:"owner"`
	Generation uint64 `json:"generation"`
}

// coordinatorBoot is the public identity of one service lifetime. A restart
// changes BootID; only an explicit handoff changes the durable generation.
type coordinatorBoot struct {
	Owner      string `json:"owner"`
	Generation uint64 `json:"generation"`
	BootID     string `json:"boot_id"`
}

type coordinatorClaim struct {
	owner coordinatorOwner
	lock  *os.File
}

func (claim *coordinatorClaim) release() { claim.lock.Close() }

func ownerPath() string { return filepath.Join(home(), "coordinator.json") }
func ownerFor(c Config) (coordinatorOwner, error) {
	f, err := os.Open(ownerPath())
	if err != nil {
		return coordinatorOwner{}, errors.New("missing or invalid coordinator identity")
	}
	defer f.Close()
	return readOwner(c, f)
}
func readOwner(c Config, f *os.File) (coordinatorOwner, error) {
	var current coordinatorOwner
	raw, err := io.ReadAll(f)
	if err != nil || decode(raw, &current) != nil || current.Protocol != Protocol || current.Instance != c.Instance || !safeID.MatchString(current.Owner) || current.Generation == 0 {
		return current, errors.New("missing or invalid coordinator identity")
	}
	return current, nil
}
func claimOwner(c Config, args []string) (*coordinatorClaim, error) {
	// Hold this lock before reading the generation through the entire lifetime
	// of serve(). A stale launch cannot pass the check then wait for a transfer.
	f, err := os.Open(ownerPath())
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("coordinator already active or transferring")
	}
	fi, err := f.Stat()
	live, statErr := os.Lstat(ownerPath())
	if err != nil || statErr != nil || !live.Mode().IsRegular() || !os.SameFile(fi, live) {
		f.Close()
		return nil, errors.New("coordinator ownership changed")
	}
	current, err := readOwner(c, f)
	if err != nil {
		f.Close()
		return nil, err
	}
	owner, generation := "local", "1"
	if len(args) == 2 {
		owner, generation = args[0], args[1]
	} else if len(args) != 0 {
		f.Close()
		return nil, errors.New("expected OWNER GENERATION")
	}
	if owner != current.Owner || strconv.FormatUint(current.Generation, 10) != generation {
		f.Close()
		return nil, errors.New("stale coordinator owner or generation")
	}
	return &coordinatorClaim{owner: current, lock: f}, nil
}
func coordinatorCLI(ctx context.Context, c Config, args []string) error {
	if len(args) == 1 && args[0] == "status" {
		current, err := ownerFor(c)
		if err != nil {
			return err
		}
		printJSON(current)
		return nil
	}
	if len(args) != 4 || args[0] != "transfer" || !safeID.MatchString(args[3]) || args[3] == args[1] {
		return errors.New("usage: coordinator transfer OWNER GENERATION NEW_OWNER")
	}
	claim, err := claimOwner(c, args[1:3])
	if err != nil {
		return err
	}
	defer claim.release()
	// Reuse the daemon writer lock and the original ledger, including budget and
	// idempotency receipts. Never authorize a takeover of an unresolved action.
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.close()
	ids, err := s.db.IDs(false)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := s.get(id)
		if err != nil {
			return err
		}
		if !one(r.State, "paused", "ready", "cancelled", "awaiting_review", "blocked", "waiting", "choosing") {
			return fmt.Errorf("drain or pause run %s before transfer", id)
		}
		for _, a := range r.Attempts {
			if one(a.Status, "running", "unknown") {
				return fmt.Errorf("reconcile attempt %s before transfer", a.ID)
			}
		}
	}
	current, err := ownerFor(c)
	if err != nil {
		return err
	}
	if current != claim.owner {
		return errors.New("coordinator ownership changed")
	}
	if current.Generation == ^uint64(0) {
		return errors.New("generation exhausted")
	}
	current.Generation++
	current.Owner = args[3]
	if err = atomicFile(ownerPath(), jsonBytes(current)); err != nil {
		return err
	}
	printJSON(current)
	return nil
}
