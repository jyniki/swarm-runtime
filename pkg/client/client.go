// Package client connects trusted administrative tools to a local Swarm Runtime.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/jyniki/swarm-runtime/internal/auth"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

var ErrContract = errors.New("runtime contract or instance mismatch")
var ErrPreflight = errors.New("runtime health check failed before dispatch")

type HTTPError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Message) }

type Client struct {
	base      string
	instance  string
	authorize func(*http.Request)
}

// NewAdmin accepts only a 127.0.0.1:port address and an administrator token.
func NewAdmin(address, token string) (*Client, error) {
	endpoint, err := netip.ParseAddrPort(address)
	if err != nil || endpoint.Port() == 0 || endpoint.Addr().String() != "127.0.0.1" {
		return nil, errors.New("use a loopback address or SSH tunnel")
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("missing administrator token")
	}
	return &Client{
		base:      "http://" + endpoint.String() + "/v1/",
		instance:  auth.Instance(token),
		authorize: func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) },
	}, nil
}

// Call verifies the instance before GET (nil payload) or POST. On a lost write
// response, look up the receipt by the original key before taking further action.
func (c *Client) Call(ctx context.Context, route string, payload any, key string) ([]byte, error) {
	if c == nil || c.authorize == nil {
		return nil, ErrContract
	}
	health, err := c.request(ctx, "health", nil, "")
	if err != nil {
		if payload != nil {
			return nil, fmt.Errorf("%w: %w", ErrPreflight, err)
		}
		return nil, err
	}
	var h struct {
		Protocol, Version, Instance string
		Capabilities                []string
		Adapters                    adapter.Bindings
		Policy                      adapter.RoutingPolicy `json:"routing_policy"`
	}
	if json.Unmarshal(health, &h) != nil || h.Protocol != protocol.Version || h.Version != protocol.RuntimeVersion || h.Instance != c.instance || !slices.Contains(h.Capabilities, "admin") || h.Adapters.Validate() != nil || h.Policy.Validate() != nil {
		return nil, ErrContract
	}
	if route == "health" {
		return health, nil
	}
	return c.request(ctx, route, payload, key)
}

var localHTTP = http.Client{
	Timeout:       35 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (c *Client) request(ctx context.Context, route string, payload any, key string) ([]byte, error) {
	method := http.MethodGet
	var rd io.Reader
	if payload != nil {
		method = http.MethodPost
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+route, rd)
	if err != nil {
		return nil, err
	}
	req.GetBody = nil
	c.authorize(req)
	auth.SetProtocol(req, c.instance)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	resp, err := localHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		message := "invalid runtime error response"
		code := protocol.CodeInternal
		var envelope protocol.Error
		if json.Unmarshal(b, &envelope) == nil {
			if envelope.Code != "" {
				code = envelope.Code
			}
			if envelope.Message != "" {
				message = envelope.Message
			}
		}
		if len(message) > 500 {
			message = strings.ToValidUTF8(message[:500], "?") + "…"
		}
		return nil, &HTTPError{StatusCode: resp.StatusCode, Code: code, Message: message}
	}
	return b, nil
}
