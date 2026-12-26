package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jyniki/swarm-runtime/internal/routing"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

type modelCheckRow struct {
	Role   string `json:"role"`
	Model  string `json:"model"`
	Status string `json:"status"`
}
type catalogReceipt struct {
	studioService
	Protocol string          `json:"protocol"`
	Checks   []modelCheckRow `json:"checks"`
}

type catalogResult struct {
	status string
	ids    map[string]bool
}

func (r catalogResult) forModel(model string) string {
	if r.status != "" {
		return r.status
	}
	if r.ids[model] || r.ids[modelID(model)] {
		return "listed"
	}
	return "not_listed"
}

func modelCheckFailure(res *http.Response) string {
	code := res.StatusCode
	switch code {
	case http.StatusOK:
		return ""
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusTooManyRequests:
		return rejectedFailure(code, res.Body, "", "")
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return "unsupported"
	}
	if code >= 300 && code < 400 {
		return "redirect"
	}
	return "unknown"
}

func readCatalog(ctx context.Context, endpoint, key string) catalogResult {
	unknown := catalogResult{status: "unknown"}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/models", nil)
	if err != nil {
		return unknown
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	req.Close = true
	res, err := nativeHTTP.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return catalogResult{status: "timeout"}
		}
		return unknown
	}
	defer res.Body.Close()
	if status := modelCheckFailure(res); status != "" {
		return catalogResult{status: status}
	}
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if errors.Is(err, context.DeadlineExceeded) {
		return catalogResult{status: "timeout"}
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Error json.RawMessage `json:"error"`
	}
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &list) != nil || list.Data == nil || list.Error != nil && string(list.Error) != "null" {
		return unknown
	}
	ids := make(map[string]bool, len(list.Data))
	for _, model := range list.Data {
		if model.ID == "" || strings.TrimSpace(model.ID) != model.ID {
			return unknown
		}
		ids[model.ID] = true
	}
	return catalogResult{ids: ids}
}

type modelList struct {
	Protocol string   `json:"protocol"`
	Role     string   `json:"role"`
	Status   string   `json:"status"`
	Models   []string `json:"models"`
	Filtered bool     `json:"filtered"`
}

var privateModelPart = regexp.MustCompile(`(?i)(^|/)(sk[-_]|ghp_|github_pat_|xoxb-|bearer|eyj|akia|aiza|token-|secret-|[a-z0-9]{32,}(/|$))`)

func validCatalogKey(key string) bool {
	return key != "" && len(key) <= 16384 && strings.IndexFunc(key, func(c rune) bool { return c < 33 || c > 126 }) < 0
}

func discoverModels(parent context.Context, args []string) (modelList, error) {
	if len(args) != 2 || !one(args[0], "controller", "worker") || routing.ValidateEndpoint(args[1]) != nil {
		return modelList{}, errProviders
	}
	key := providerKey(args[0])
	if !validCatalogKey(key) {
		return modelList{}, errProviders
	}
	ctx, cancel := context.WithTimeout(parent, 7*time.Second)
	defer cancel()
	catalog := readCatalog(ctx, strings.TrimSuffix(args[1], "/"), key)
	result := modelList{Protocol: Protocol, Role: args[0], Status: catalog.status, Models: []string{}}
	if catalog.status != "" {
		return result, nil
	}
	result.Status = "ok"
	for id := range catalog.ids {
		if !adapter.ValidModel("api/"+id) || privateModelPart.MatchString(id) || strings.Contains(id, key) {
			result.Filtered = true
			continue
		}
		result.Models = append(result.Models, id)
	}
	slices.Sort(result.Models)
	if len(result.Models) > 2048 {
		result.Models = result.Models[:2048]
		result.Filtered = true
	}
	return result, nil
}

func checkCatalog(ctx context.Context, endpoints adapter.Endpoints) ([]modelCheckRow, error) {
	if !validStudioProviders(endpoints) {
		return nil, errProviders
	}
	rows := []modelCheckRow{{"controller", endpoints.ControllerModel, ""}, {"worker", endpoints.WorkerModel, ""}}
	type destination struct{ endpoint, key string }
	groups := map[destination][]int{}
	for i, address := range []string{endpoints.Controller, endpoints.Worker} {
		key := providerKey(rows[i].Role)
		if !validCatalogKey(key) {
			return nil, errProviders
		}
		dst := destination{strings.TrimSuffix(address, "/"), key}
		groups[dst] = append(groups[dst], i)
	}
	var wg sync.WaitGroup
	for dst, indices := range groups {
		wg.Go(func() {
			result := readCatalog(ctx, dst.endpoint, dst.key)
			for _, i := range indices {
				rows[i].Status = result.forModel(rows[i].Model)
			}
		})
	}
	wg.Wait()
	return rows, nil
}

func studioCheckTimeout(action string) time.Duration {
	if inferenceAction(action) {
		return studioGenerationTimeout
	}
	return 7 * time.Second
}

func (s studioService) serveModelCheck(parent context.Context, conn net.Conn, c Config, action, requestID string) {
	defer conn.Close()
	limit := studioCheckTimeout(action)
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	_ = conn.SetDeadline(time.Now().Add(limit + time.Second))
	binding, _, err := studioBinding(c)
	if err != nil || binding != s.Binding || !c.Grants[0].Control || !c.Grants[0].valid(ctx, c) {
		return
	}
	if inferenceAction(action) {
		row, err := checkInference(ctx, c.Providers, strings.TrimPrefix(action, "test-"), requestID)
		if err == nil && parent.Err() == nil {
			_ = json.NewEncoder(conn).Encode(inferenceReceipt{s, draftReceipt{requestID, Protocol, row}})
		}
		return
	}
	rows, err := checkCatalog(ctx, c.Providers)
	if err != nil || parent.Err() != nil {
		return
	}
	_ = json.NewEncoder(conn).Encode(catalogReceipt{s, Protocol, rows})
}
