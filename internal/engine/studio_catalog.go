package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

type catalogRow struct {
	Role   string `json:"role"`
	Model  string `json:"model"`
	Status string `json:"status"`
}
type catalogReceipt struct {
	studioService
	Protocol string       `json:"protocol"`
	Checks   []catalogRow `json:"checks"`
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
	switch res.StatusCode {
	case http.StatusUnauthorized:
		return catalogResult{status: "unauthorized"}
	case http.StatusForbidden:
		return catalogResult{status: "forbidden"}
	case http.StatusTooManyRequests:
		return catalogResult{status: "limited"}
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return catalogResult{status: "unsupported"}
	case http.StatusOK:
	default:
		if res.StatusCode >= 300 && res.StatusCode < 400 {
			return catalogResult{status: "redirect"}
		}
		return unknown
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

func checkCatalog(ctx context.Context, endpoints adapter.Endpoints) ([]catalogRow, error) {
	if !validStudioProviders(endpoints) {
		return nil, errProviders
	}
	rows := []catalogRow{{"controller", endpoints.ControllerModel, ""}, {"worker", endpoints.WorkerModel, ""}, {"classifier", endpoints.ClassifierModel, ""}}
	type destination struct{ endpoint, key string }
	groups := map[destination][]int{}
	for i, address := range []string{endpoints.Controller, endpoints.Worker, endpoints.Classifier} {
		key := providerKey(rows[i].Role)
		if key == "" || len(key) > 16384 || strings.IndexFunc(key, func(c rune) bool { return c < 33 || c > 126 }) >= 0 {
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

func (s studioService) serveCatalog(parent context.Context, conn net.Conn, c Config) {
	defer conn.Close()
	ctx, cancel := context.WithTimeout(parent, 7*time.Second)
	defer cancel()
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
	binding, _, err := studioBinding(c)
	if err != nil || binding != s.Binding || !c.Grants[0].Control || !c.Grants[0].valid(ctx, c) {
		return
	}
	rows, err := checkCatalog(ctx, c.Providers)
	if err != nil || parent.Err() != nil {
		return
	}
	_ = json.NewEncoder(conn).Encode(catalogReceipt{s, Protocol, rows})
}
