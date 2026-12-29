package modelkit

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

const CapabilityRevision = "modelkit/2"

func CapabilityID(endpoint, model, protocol string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{CapabilityRevision, strings.TrimSuffix(endpoint, "/"), model, protocol}, "\x00")))
	return hex.EncodeToString(sum[:])
}

func EffortParameter(protocol string) string {
	switch protocol {
	case "responses":
		return "reasoning.effort"
	case "chat/completions":
		return "reasoning_effort"
	case "messages":
		return "output_config.effort"
	}
	return ""
}

type Profile struct {
	Provider string
	ID       string
	levels   [4]string
}

var profiles = map[string][4]string{
	"deepseek":   {"low", "high", "high", "max"},
	"openai":     {"low", "medium", "high", "xhigh"},
	"compatible": {"low", "medium", "high", "xhigh"},
}

func Resolve(model string) (Profile, error) {
	if !adapter.ValidModel(model) {
		return Profile{}, errors.New("invalid model binding")
	}
	provider, id, _ := strings.Cut(model, "/")
	levels, ok := profiles[provider]
	if !ok {
		levels = profiles["compatible"]
	}
	return Profile{Provider: provider, ID: id, levels: levels}, nil
}

func Levels(model string) []string {
	profile, err := Resolve(model)
	if err != nil {
		return []string{}
	}
	return slices.Compact(profile.levels[:])
}

func Targets() []string { return []string{"low", "medium", "high", "max"} }

func (p Profile) Effort(target string) (string, error) {
	i := slices.Index(Targets(), target)
	if i < 0 || p.levels[i] == "" {
		return "", errors.New("unsupported reasoning target")
	}
	return p.levels[i], nil
}

func OfficialSource(name string) bool {
	return name == "OPENAI_API_KEY" || name == "DEEPSEEK_API_KEY"
}

func MatchesOfficialSource(name, endpoint, model string) bool {
	if !OfficialSource(name) || !adapter.ValidModel(model) {
		return false
	}
	service := strings.ToLower(strings.TrimSuffix(name, "_API_KEY"))
	base := strings.TrimSuffix(endpoint, "/")
	return strings.HasPrefix(model, service+"/") && (base == "https://api."+service+".com/v1" || service == "deepseek" && base == deepSeekMessages)
}
