package engine

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func jcodeLocalModel(model, wire string) string {
	switch wire {
	case "responses":
		id := modelID(model)
		if strings.HasPrefix(id, "gpt-") && !strings.Contains(id, "/") {
			return id
		}
		return "gpt-5.5"
	case "messages":
		return "claude-sonnet-4-5"
	}
	return model
}

func jcodeTransport(dir, addr, token, model, wire string) ([]string, []string, error) {
	if !adapter.ValidBinding(adapter.Jcode, model, wire) {
		return nil, nil, errProviders
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "XDG_CONFIG_HOME=" + dir + "/config", "JCODE_HOME=" + dir, "JCODE_NO_TELEMETRY=1", "NO_PROXY=127.0.0.1", "LANG=en_US.UTF-8", "JCODE_CROSS_PROVIDER_FAILOVER=0", "JCODE_MAX_RETRIES=0"}
	var args []string
	switch wire {
	case "chat/completions":
		text := fmt.Sprintf("[providers.swarm_native]\ntype = \"openai-compatible\"\nbase_url = %q\napi_key_env = \"SWARM_PROXY\"\ndefault_model = %q\nsupports_reasoning_effort = true\n", addr, model)
		if err := atomicFile(filepath.Join(dir, "config.toml"), []byte(text)); err != nil {
			return nil, nil, err
		}
		env = append(env, "SWARM_PROXY="+token)
		args = []string{"--provider-profile", "swarm_native"}
	case "responses":
		env = append(env, "OPENAI_API_KEY="+token, "OPENAI_BASE_URL="+addr, "JCODE_OPENAI_API_BASE="+addr, "JCODE_OPENAI_TRANSPORT=https", "JCODE_OPENAI_PREWARM=0")
		args = []string{"--provider", "openai-api"}
	case "messages":
		env = append(env, "ANTHROPIC_API_KEY="+token, "ANTHROPIC_BASE_URL="+addr, "JCODE_ANTHROPIC_API_BASE="+addr)
		args = []string{"--provider", "anthropic-api"}
	}
	return append(args, "--model", jcodeLocalModel(model, wire)), env, nil
}

func relayAuthorized(q *http.Request, wire, token string) bool {
	got, want := q.Header.Get("Authorization"), "Bearer "+token
	if wire == "messages" {
		got, want = q.Header.Get("X-Api-Key"), token
	}
	return token != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func normalizeJcode(raw []byte, model, wire string) ([]byte, error) {
	var payload map[string]json.RawMessage
	var local string
	if json.Unmarshal(raw, &payload) != nil || json.Unmarshal(payload["model"], &local) != nil || (local != model && local != jcodeLocalModel(model, wire)) {
		return nil, errors.New("unexpected worker model")
	}
	payload["model"] = jsonBytes(model)
	if wire == "responses" {
		for _, k := range []string{"context_management", "service_tier", "prompt_cache_key"} {
			delete(payload, k)
		}
	}
	return jsonBytes(payload), nil
}

func jcodeSystem(body []byte, wire string) string {
	var request struct {
		Instructions string
		System       json.RawMessage
		Messages     []struct {
			Role    string
			Content json.RawMessage
		}
	}
	if json.Unmarshal(body, &request) != nil {
		return ""
	}
	switch wire {
	case "responses":
		return request.Instructions
	case "messages":
		var blocks []struct{ Type, Text string }
		if json.Unmarshal(request.System, &blocks) == nil && len(blocks) > 0 && blocks[0].Type == "text" {
			return blocks[0].Text
		}
		var system string
		if json.Unmarshal(request.System, &system) == nil {
			return system
		}
	case "chat/completions":
		var system string
		if len(request.Messages) > 0 && request.Messages[0].Role == "system" && json.Unmarshal(request.Messages[0].Content, &system) == nil {
			return system
		}
	}
	return ""
}
