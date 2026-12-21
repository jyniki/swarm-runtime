package engine

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"unicode/utf8"

	"github.com/jyniki/swarm-runtime/internal/delivery"
)

func deliveryView(ctx context.Context, r *Run, q *http.Request) (object, error) {
	bad := errors.New("unverified or stale delivery")
	if verifyDelivery(ctx, r) != nil {
		return nil, bad
	}
	params, err := url.ParseQuery(q.URL.RawQuery)
	if err != nil {
		return nil, bad
	}
	for field := range params {
		if field != "revision" && field != "offset" {
			if page := historyPage(r, params); page != nil {
				return page, nil
			}
			return nil, bad
		}
	}
	a := r.latest("@integration")
	if a == nil || a.Result.Hash == "" || len(a.Result.Files) == 0 {
		return nil, bad
	}
	// Render the bytes originally reviewed. Never accept a path from the client.
	b, err := loadPatch(a.Result.Patch, a.Result.Hash)
	if err != nil {
		return nil, bad
	}
	parts := delivery.Parts(b)
	if len(parts) != len(a.Result.Files) {
		return nil, bad
	}
	offset := 0
	if raw := params.Get("offset"); raw != "" {
		offset, err = strconv.Atoi(raw)
		if err != nil || offset < 0 || offset >= len(parts) {
			return nil, bad
		}
	}
	files, next := patchPage(a.Result.Files, parts, offset)
	view := object{"worktree": r.Delivery, "hash": a.Result.Hash, "revision": r.Revision, "epoch": r.Epoch, "files": files, "checks": r.Request.Checks, "next_offset": next}
	if offset == 0 && r.Request.Source == "studio" {
		if previous := previousDelivery(r); previous != nil {
			view["previous"] = previous
		}
	}
	return view, nil
}

func patchPage(paths []string, parts [][]byte, offset int) ([]object, int) {
	files := []object{}
	remaining := 2 << 20
	next := 0
	for i := offset; i < len(parts); i++ {
		part := parts[i]
		binary, omitted := delivery.PreviewLimits(part)
		omitted = omitted || !utf8.Valid(part)
		if binary || omitted {
			part = nil
		}
		if len(part) > remaining || len(files) >= 100 {
			next = i
			break
		}
		remaining -= len(part)
		files = append(files, object{"path": paths[i], "patch_hash": digest(parts[i]), "binary": binary, "diff": string(part), "omitted": omitted})
	}
	return files, next
}
