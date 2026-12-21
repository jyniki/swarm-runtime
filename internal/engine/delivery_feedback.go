package engine

import (
	"errors"
	"strconv"
	"strings"

	"github.com/jyniki/swarm-runtime/internal/delivery"
)

const reviewHeader = "审查意见 · 计划 v"

// A submitted line reference binds both the row in the immutable Git patch
// and the signed line number in the old/new file. Do not guess from a filename.
func validateReviewFeedback(r *Run, cmd Command) error {
	if !strings.HasPrefix(cmd.Value, reviewHeader) {
		return nil
	}
	bad := errors.New("stale or invalid review anchor")
	raw, ok := strings.CutPrefix(cmd.Value, reviewHeader+strconv.Itoa(r.Revision)+"\n")
	var notes []delivery.Note
	if !ok || r.Goal == nil || cmd.Task == "" || cmd.Task != r.Goal.DeliveryHash || decode([]byte(raw), &notes) != nil || len(notes) == 0 {
		return bad
	}
	a := r.latest("@integration")
	if a == nil || a.Result.Hash != cmd.Task {
		return bad
	}
	patch, err := loadPatch(a.Result.Patch, cmd.Task)
	if err != nil {
		return bad
	}
	if !delivery.Matches(patch, a.Result.Files, notes) {
		return bad
	}
	return nil
}
