package modelkit

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
)

var client = &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func Catalog(ctx context.Context, endpoint, key string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(endpoint, "/")+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Close = true
	return send(req, key, "application/json")
}

func Post(ctx context.Context, endpoint, path, key, accept string, body []byte, checkID string) (*http.Response, error) {
	if path != "/responses" && path != "/chat/completions" {
		return nil, errors.New("unsupported provider path")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(endpoint, "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if checkID != "" {
		req.Header.Set("X-Client-Request-Id", checkID)
	}
	return send(req, key, accept)
}

func send(req *http.Request, key, accept string) (*http.Response, error) {
	if key == "" {
		return nil, errors.New("missing provider credential")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", accept)
	return client.Do(req)
}
