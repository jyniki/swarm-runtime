package modelkit

import (
	"encoding/json"
	"errors"
)

type Generation struct {
	Path, Mapped string
	Body         []byte
}

func (p Profile) Encode(protocol, target string, payload map[string]json.RawMessage) (Generation, error) {
	mapped, err := p.Effort(target)
	if err != nil || payload == nil {
		return Generation{}, errors.New("invalid generation")
	}
	effort, _ := json.Marshal(mapped)
	wire := Generation{Mapped: mapped}
	payload["model"], _ = json.Marshal(p.ID)
	switch protocol {
	case "messages":
		if p.Provider != "deepseek" {
			return Generation{}, errors.New("unsupported messages provider")
		}
		wire.Path = "/v1/messages"
		for _, field := range []string{"reasoning", "reasoning_effort", "stream_options", "service_tier", "context_management", "prompt_cache_key"} {
			delete(payload, field)
		}
		payload["thinking"] = json.RawMessage(`{"type":"enabled"}`)
		payload["output_config"], err = json.Marshal(map[string]string{"effort": mapped})
		if err != nil {
			return Generation{}, err
		}
	case "responses":
		wire.Path = "/responses"
		delete(payload, "reasoning_effort")
		obj, err := objectField(payload, "reasoning")
		if err != nil {
			return Generation{}, err
		}
		obj["effort"] = effort
		payload["reasoning"], err = json.Marshal(obj)
		if err != nil {
			return Generation{}, err
		}
	case "chat/completions":
		wire.Path = "/chat/completions"
		delete(payload, "reasoning")
		payload["reasoning_effort"] = effort
		if string(payload["stream"]) == "true" {
			options, err := objectField(payload, "stream_options")
			if err != nil {
				return Generation{}, err
			}
			options["include_usage"] = json.RawMessage("true")
			payload["stream_options"], err = json.Marshal(options)
			if err != nil {
				return Generation{}, err
			}
		}
	default:
		return Generation{}, errors.New("unsupported protocol")
	}
	wire.Body, err = json.Marshal(payload)
	return wire, err
}

func objectField(payload map[string]json.RawMessage, name string) (map[string]json.RawMessage, error) {
	fields := map[string]json.RawMessage{}
	if raw, ok := payload[name]; ok && (json.Unmarshal(raw, &fields) != nil || fields == nil) {
		return nil, errors.New("invalid protocol options")
	}
	return fields, nil
}
