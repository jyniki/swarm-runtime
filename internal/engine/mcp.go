package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
)

type object = map[string]any

var methods = map[string][]string{"run": {"project", "goal", "key"}, "list": {}, "inspect": {"id"}, "events": {"id"}, "artifacts": {"id"}, "message": {"id", "value", "key"}, "pause": {"id", "key"}, "resume": {"id", "key"}, "cancel": {"id", "key"}, "select": {"id", "value", "key"}, "retry": {"id", "value", "key"}, "bind": {"id", "source", "ref", "key"}}

func toolList() []object {
	var list []object
	for name, req := range methods {
		props := object{}
		for _, k := range req {
			props[k] = object{"type": "string", "minLength": 1}
		}
		if name == "run" {
			for _, k := range []string{"mode", "commander", "acceptance", "source", "ref", "base"} {
				props[k] = object{"type": "string"}
			}
		}
		description := "Swarm " + name + ". Use stable key per mutating request; reuse on retries. Use inspect for run state."
		if name == "events" {
			props["after"] = object{"type": "string", "pattern": "^[0-9]+$"}
			description = "Read one page of Swarm events. Pass the last seq as a decimal string in after for the same Run until the page is empty."
		}
		list = append(list, object{"name": "swarm_" + name, "description": description, "inputSchema": object{"type": "object", "properties": props, "required": req, "additionalProperties": false}})
	}
	return list
}
func tool(ctx context.Context, name string, a map[string]string) ([]byte, error) {
	op := strings.TrimPrefix(name, "swarm_")
	keys, ok := methods[op]
	if !ok || name == op {
		return nil, errors.New("unknown tool")
	}
	for _, k := range keys {
		if a[k] == "" {
			return nil, errors.New("missing " + k)
		}
	}
	id := a["id"]
	if id != "" && !safeID.MatchString(id) {
		return nil, errors.New("invalid id")
	}
	switch op {
	case "list":
		return call(ctx, "runs", nil, "")
	case "run":
		return call(ctx, "runs", Request{Goal: a["goal"], Project: a["project"], Acceptance: a["acceptance"], Base: a["base"], Mode: a["mode"], Commander: a["commander"], Source: a["source"], Reference: a["ref"]}, a["key"])
	case "inspect":
		return call(ctx, "runs/"+id, nil, "")
	case "events":
		path := "runs/" + id + "/events"
		if raw, ok := a["after"]; ok {
			if _, err := parseCursor(raw); err != nil {
				return nil, err
			}
			path += "?after=" + raw
		}
		return call(ctx, path, nil, "")
	case "artifacts":
		return call(ctx, "runs/"+id+"/"+op, nil, "")
	}
	cmd := Command{Op: op, Value: a["value"], Source: a["source"], Reference: a["ref"]}
	if op == "retry" {
		cmd.Task = cmd.Value
		cmd.Value = ""
	}
	return sendCommand(ctx, id, cmd, a["key"])
}
func mcp(ctx context.Context) error { return serveMCP(ctx, nil) }

type scopedMCP interface {
	instructions() string
	tools() []object
	tool(context.Context, string, map[string]string) ([]byte, error)
}

func serveMCP(ctx context.Context, scope scopedMCP) error {
	tools, invoke := toolList, tool
	if scope != nil {
		tools, invoke = scope.tools, scope.tool
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 4096), MaxPayload)
	enc := json.NewEncoder(os.Stdout)
	for sc.Scan() {
		var rpc struct {
			ID     json.RawMessage
			Method string
			Params struct {
				Name            string
				ProtocolVersion string
				Arguments       map[string]string
			}
		}
		if e := json.Unmarshal(sc.Bytes(), &rpc); e != nil {
			enc.Encode(object{"jsonrpc": "2.0", "id": nil, "error": object{"code": -32700, "message": "Invalid request"}})
			continue
		}
		if rpc.ID == nil {
			continue
		}
		res := object{"jsonrpc": "2.0", "id": rpc.ID}
		switch rpc.Method {
		case "initialize":
			version := rpc.Params.ProtocolVersion
			if !one(version, "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25") {
				version = "2025-06-18"
			}
			info := object{"protocolVersion": version, "capabilities": object{"tools": object{}}, "serverInfo": object{"name": "swarm", "version": Version}}
			if scope != nil {
				info["instructions"] = scope.instructions()
			}
			res["result"] = info
		case "ping":
			res["result"] = object{}
		case "tools/list":
			res["result"] = object{"tools": tools()}
		case "tools/call":
			b, e := invoke(ctx, rpc.Params.Name, rpc.Params.Arguments)
			if e != nil {
				b = []byte(e.Error())
			}
			res["result"] = object{"content": []object{{"type": "text", "text": string(b)}}, "isError": e != nil}
		default:
			res["error"] = object{"code": -32601, "message": "Method not found"}
		}
		if e := enc.Encode(res); e != nil {
			return e
		}
	}
	return sc.Err()
}
