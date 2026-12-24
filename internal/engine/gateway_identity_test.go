package engine

import (
	"encoding/json"
	"testing"
)

func TestGatewayIdentity(t *testing.T) {
	status := map[string]any{"running": true, "role": "serve", "pid": 25, "started": "2026-12-24T11:28:47Z", "addr": "127.0.0.1:3425", "url": "http://127.0.0.1:3425", "version": "0.1.7420", "file": "private"}
	read := func() gatewayProcess {
		b, err := json.Marshal(status)
		must(t, err)
		return parseGatewayProcess(b, "http://127.0.0.1:3425/v1", "magpie 0.1.7420")
	}
	initial := read()
	if initial == (gatewayProcess{}) {
		t.Fatal("running service not recognized")
	}
	for k, v := range map[string]any{"pid": 0, "started": "bad", "running": false, "addr": "127.0.0.1:3426", "url": "http://localhost:3425", "version": "0.1.7421", "role": ""} {
		previous := status[k]
		status[k] = v
		if read() != (gatewayProcess{}) {
			t.Errorf("accepted wrong %s", k)
		}
		status[k] = previous
	}
	for k, v := range map[string]any{"pid": 26, "started": "2026-12-24T11:28:48Z"} {
		previous := status[k]
		status[k] = v
		if read() == initial {
			t.Errorf("missed restart with new %s", k)
		}
		status[k] = previous
	}
}
