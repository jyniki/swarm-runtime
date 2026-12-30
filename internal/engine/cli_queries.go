package engine

import (
	"context"
	"encoding/json"
	"errors"
)

func current(ctx context.Context, id string) (Run, error) {
	r, _, err := readRunSnapshot(ctx, id)
	return r, err
}
func readRunSnapshot(ctx context.Context, id string) (Run, []byte, error) {
	var r Run
	if !safeID.MatchString(id) {
		return r, nil, errors.New("invalid id")
	}
	b, e := call(ctx, "runs/"+id, nil, "")
	if e == nil {
		e = json.Unmarshal(b, &r)
	}
	return r, b, e
}
func sendCommand(ctx context.Context, id string, cmd Command, key string) ([]byte, error) {
	r, e := current(ctx, id)
	if e != nil {
		return nil, e
	}
	if cmd.Epoch == 0 {
		cmd.Epoch = r.Epoch
	}
	if cmd.Revision == 0 {
		cmd.Revision = r.Revision
	}
	return call(ctx, "runs/"+id+"/commands", cmd, key)
}
