package protocol_test

import (
	"encoding/json"
	"testing"

	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

func TestWireFormat(t *testing.T) {
	if protocol.Version != "swarm/4" {
		t.Fatal(protocol.Version)
	}
	for _, tc := range []struct {
		value any
		wire  string
	}{
		{protocol.Command{Op: "pause", Epoch: 3, Revision: 1}, `{"op":"pause","epoch":3,"revision":1}`},
		{protocol.Receipt{OperationID: "edit", RunID: "r", GoalID: "g", AppliedRevision: 2, Revision: 1, Epoch: 4, Status: "applied"}, `{"operation_id":"edit","run_id":"r","goal_id":"g","applied_revision":2,"revision":1,"epoch":4,"status":"applied"}`},
		{protocol.TurnPage{Through: 9, Items: []protocol.Turn{}}, `{"through":9,"next_after":0,"items":[]}`},
	} {
		got, err := json.Marshal(tc.value)
		if err != nil || string(got) != tc.wire {
			t.Errorf("%T: %s %v", tc.value, got, err)
		}
	}
}
