package engine

import (
	"errors"
	"strings"

	"github.com/jyniki/swarm-runtime/internal/modelkit"
)

type providerSources struct{ controller, worker string }

func parseProviderSources(args []string) (providerSources, []string, error) {
	var sources providerSources
	for len(args) > 0 && strings.HasPrefix(args[0], "--") {
		var field *string
		switch args[0] {
		case "--controller-key-env":
			field = &sources.controller
		case "--worker-key-env":
			field = &sources.worker
		}
		if field == nil || *field != "" || len(args) < 2 || !modelkit.OfficialSource(args[1]) {
			return providerSources{}, nil, errors.New("expected one official API key variable name per channel: OPENAI_API_KEY or DEEPSEEK_API_KEY")
		}
		*field = args[1]
		args = args[2:]
	}
	return sources, args, nil
}

func (m nativeProviderAdapter) binding(role string) (string, string, string) {
	switch role {
	case "controller":
		return m.endpoints.Controller, m.endpoints.ControllerModel, m.sources.controller
	case "worker":
		return m.endpoints.Worker, m.endpoints.WorkerModel, m.sources.worker
	}
	return "", "", ""
}

func (m nativeProviderAdapter) key(role string) (string, string) {
	endpoint, model, source := m.binding(role)
	direct := ""
	if role == "controller" {
		direct = m.endpoints.ControllerKey
	} else if role == "worker" {
		direct = m.endpoints.WorkerKey
	}
	if direct != "" {
		return validateProviderKey(direct)
	}
	if source == "" {
		return providerKey(role)
	}
	if !modelkit.MatchesOfficialSource(source, endpoint, model) {
		return "", "key_source_mismatch"
	}
	return readProviderKey(source)
}
