package engine

import (
	"bytes"
	"net/url"
	"path/filepath"
	"strconv"
	"unicode/utf8"

	"github.com/jyniki/swarm-runtime/internal/plan"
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

type archivedReview struct {
	version GoalRevision
	paths   []string
	parts   [][]byte
	hashes  map[string]string
}

func previousDelivery(r *Run) object {
	prior := reviewedPatch(r)
	if prior == nil {
		return nil
	}
	h := prior.version
	return object{"revision": h.Revision, "goal_revision": h.GoalRevision, "epoch": h.Epoch, "hash": h.DeliveryHash, "files": prior.hashes}
}

// A previous delivery is a comparison hint, not evidence for the current
// delivery. Never fall back to an older revision when the last one is corrupt.
func reviewedPatch(r *Run) *archivedReview {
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
		if binary || omitted || !utf8.Valid(part) || !plan.ValidPath(path) || files[path] != "" {
			return nil
		}
		files[path] = digest(part)
	}
	return &archivedReview{version: h, paths: a.Result.Files, parts: parts, hashes: files}
}

// Historical delivery reads are selected by version, never by a patch path.
// The surrounding /delivery handler has already validated the grant, the
// current goal evidence and project checks; recheck both bindings on every page.
func historyPage(r *Run, params url.Values) object {
	if r.Request.Source != "studio" || r.Goal == nil || !r.Goal.Verified {
		return nil
	}
	prior := reviewedPatch(r)
	if prior == nil {
		return nil
	}
	h := prior.version
	expected := map[string]string{
		"goal": r.Goal.ID, "base": r.Request.Base, "revision": strconv.Itoa(r.Revision),
		"current_hash": r.Goal.DeliveryHash, "current_epoch": strconv.Itoa(r.Epoch),
		"current_goal_revision": strconv.Itoa(r.Goal.Revision),
		"previous_hash":         h.DeliveryHash, "previous_revision": strconv.Itoa(h.Revision),
		"previous_epoch": strconv.Itoa(h.Epoch), "previous_goal_revision": strconv.Itoa(h.GoalRevision),
	}
	if len(params) != len(expected)+1 || len(params["offset"]) != 1 {
		return nil
	}
	for k, v := range expected {
		if v == "" || len(params[k]) != 1 || params.Get(k) != v {
			return nil
		}
	}
	offset, err := strconv.Atoi(params.Get("offset"))
	if err != nil || offset < 0 || offset >= len(prior.parts) {
		return nil
	}
	files, next := patchPage(prior.paths, prior.parts, offset)
	return object{"run": r.ID, "goal": r.Goal.ID, "base": r.Request.Base, "revision": r.Revision, "current_epoch": r.Epoch, "current_goal_revision": r.Goal.Revision, "current_hash": r.Goal.DeliveryHash, "previous_hash": h.DeliveryHash, "previous_revision": h.Revision, "previous_epoch": h.Epoch, "previous_goal_revision": h.GoalRevision, "files": files, "next_offset": next}
}
