package modelkit

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var client = &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

const deepSeekMessages = "https://api.deepseek.com/anthropic"

func ValidMessagesEndpoint(endpoint string) bool {
	base := strings.TrimSuffix(endpoint, "/")
	if base == deepSeekMessages {
		return true
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.Path != "/anthropic" || strings.ContainsAny(base, "?#%\\") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return false
		}
	}
	return u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
}

func Catalog(ctx context.Context, endpoint, key string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(endpoint, "/")+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Close = true
	return send(req, key, "application/json")
}

func Post(ctx context.Context, endpoint, path, key, accept string, body []byte, checkID string) (*http.Response, error) {
	if path != "/responses" && path != "/chat/completions" && !(path == "/v1/messages" && ValidMessagesEndpoint(endpoint)) {
		return nil, errors.New("unsupported provider path")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(endpoint, "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if path == "/v1/messages" {
		req.Header.Set("Anthropic-Version", "2023-06-01")
	}
	if checkID != "" {
		req.Header.Set("X-Client-Request-Id", checkID)
	}
	return send(req, key, accept)
}

func send(req *http.Request, key, accept string) (*http.Response, error) {
	if key == "" {
		return nil, errors.New("missing provider credential")
	}
	if req.Header.Get("Anthropic-Version") != "" {
		req.Header.Set("X-Api-Key", key)
	} else {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Header.Set("Accept", accept)
	return client.Do(req)
}
