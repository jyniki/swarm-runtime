package engine

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"

	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

type peerDenial struct{ reason string }

func (e *peerDenial) Error() string { return "node preflight denied: " + e.reason }

func (en *Engine) projectNodeHandler(grants []*Grant) http.HandlerFunc {
	return func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		project, name := q.PathValue("project"), q.PathValue("node")
		params, err := url.ParseQuery(q.URL.RawQuery)
		if err != nil || q.Method != http.MethodGet || len(params) != 1 || len(params["base"]) != 1 {
			problem(w, protocol.CodeBadRequest)
			return
		}
		idx := slices.IndexFunc(grants, func(g *Grant) bool {
			return g.Client == "studio" && g.Project == project && g.Control && g.ExecutionMode != ""
		})
		n, ok := en.c.Nodes[name]
		if idx < 0 || !ok || !one(project, n.Projects...) {
			problem(w, protocol.CodeAuthorizationDenied)
			return
		}
		grant := grants[idx]
		ctx := q.Context()
		if grant.Base != params.Get("base") || !grant.validExecution(en.c) || !grant.valid(ctx, en.c) {
			problem(w, protocol.CodeProjectIdentity)
			return
		}
		report, status := en.c.checkProjectNode(ctx, grant, n)
		if !grant.valid(ctx, en.c) {
			problem(w, protocol.CodeProjectIdentity)
			return
		}
		reply(w, http.StatusOK, object{"project": project, "base": grant.Base, "node": name, "model_access": n.modelAccess(), "status": status, "checked_at": now(), "slots": n.Slots, "candidate_push": report.Write, "worker_channel": report.WorkerChannel, "worker_adapter": report.WorkerAdapter})
	}
}

func (c Config) checkProjectNode(ctx context.Context, grant *Grant, n Node) (nodeReport, string) {
	routes, err := checkRoutes(ctx, c)
	if err != nil {
		return nodeReport{}, "model_unavailable"
	}
	remote, write := n.Fetch[grant.Project]
	if write {
		if !safeID.MatchString(remote) {
			return nodeReport{}, "git_unavailable"
		}
		if _, err := g(ctx, grant.Root, "remote", "get-url", remote); err != nil {
			return nodeReport{}, "git_unavailable"
		}
	}
	report, err := verifyPeer(ctx, c, n, grant.Project, grant.Base, grant.Origin, routes.Fingerprint, "", write)
	if err == nil {
		return report, "ready"
	}
	var denied *peerDenial
	if errors.As(err, &denied) {
		switch denied.reason {
		case "model policy mismatch":
			return nodeReport{}, "model_unavailable"
		case "candidate publication disabled", "candidate publication remote unavailable", "git baseline mismatch", "project identity mismatch":
			return nodeReport{}, "git_unavailable"
		}
	}
	return nodeReport{}, "unavailable"
}
