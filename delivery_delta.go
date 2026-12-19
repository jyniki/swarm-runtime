package main

import (
	"bytes"
	"path/filepath"

	"swarm/internal/plan"
)

// Keep the trailing newline with its file. Adding another file to the patch
// must not make the previously last file look modified.
func reviewParts(patch []byte) [][]byte {
	var parts [][]byte
	for len(patch) > 0 {
		n := bytes.Index(patch, []byte("\ndiff --git ")) + 1
		if n == 0 {
			n = len(patch)
		}
		parts = append(parts, patch[:n])
		patch = patch[n:]
	}
	return parts
}

func previewLimits(part []byte) (binary, omitted bool) {
	return bytes.Contains(part, []byte("\nGIT binary patch\n")), len(part) > 512<<10
}

// A previous delivery is a comparison hint, not evidence for the current
// delivery. Never fall back to an older revision when the last one is corrupt.
func previousDelivery(r *Run) object {
	if r.Goal == nil || r.Request.Policy == nil {
		return nil
	}
	var h GoalRevision
	for i := len(r.Goal.History) - 1; i >= 0; i-- {
		if r.Goal.History[i].Verified {
			h = r.Goal.History[i]
			break
		}
	}
	if h.Run != r.ID || h.GoalRevision < 1 || h.GoalRevision >= r.Goal.Revision || h.Revision < 1 || h.Revision >= r.Revision || h.Epoch < 1 || h.Epoch >= r.Epoch {
		return nil
	}
	old, state := *r, *r.Goal
	state.Revision, state.DeliveryHash, state.Evidence = h.GoalRevision, h.DeliveryHash, h.Evidence
	old.Goal, old.Revision, old.Epoch = &state, h.Revision, h.Epoch
	a := old.latest("@integration")
	if a == nil || a.Kind != "integration" || a.Result.Patch != filepath.Join(attemptDir(&old, a), "review.patch") || len(a.Result.Files) > 4096 {
		return nil
	}
	old.Delivery = a.Result.Path
	if old.validateAcceptance() != nil {
		return nil
	}
	patch, err := loadPatch(a.Result.Patch, h.DeliveryHash)
	if err != nil {
		return nil
	}
	parts := reviewParts(patch)
	if len(parts) != len(a.Result.Files) {
		return nil
	}
	files := make(map[string]string, len(parts))
	for i, part := range parts {
		path := a.Result.Files[i]
		binary, omitted := previewLimits(part)
		if binary || omitted || !plan.ValidPath(path) || files[path] != "" {
			return nil
		}
		files[path] = digest(part)
	}
	return object{"revision": h.Revision, "goal_revision": h.GoalRevision, "epoch": h.Epoch, "hash": h.DeliveryHash, "files": files}
}
