// Package protocol defines the current Swarm wire format, independent of the engine and SQLite.
package protocol

const Version = "swarm/4"
const RuntimeVersion = "4.0.0-alpha.3"
const MaxPayload = 4 << 20

type Command struct {
	Op        string `json:"op"`
	Value     string `json:"value,omitempty"`
	Task      string `json:"task,omitempty"`
	Epoch     int    `json:"epoch,omitempty"`
	Revision  int    `json:"revision,omitempty"`
	Source    string `json:"source,omitempty"`
	Reference string `json:"reference,omitempty"`
}

type Event struct {
	Seq  int64  `json:"seq"`
	Run  string `json:"run_id"`
	Time string `json:"time"`
	Type string `json:"type"`
	Data any    `json:"data"`
}

type Receipt struct {
	OperationID     string `json:"operation_id"`
	RunID           string `json:"run_id"`
	GoalID          string `json:"goal_id"`
	AppliedRevision int    `json:"applied_revision"`
	Revision        int    `json:"revision"`
	Epoch           int    `json:"epoch"`
	TurnID          string `json:"turn_id,omitempty"`
	Status          string `json:"status"`
}

type Turn struct {
	Seq          int64  `json:"seq"`
	ID           string `json:"id"`
	RunID        string `json:"run_id"`
	GoalID       string `json:"goal_id"`
	GoalRevision int    `json:"goal_revision"`
	Revision     int    `json:"revision"`
	Epoch        int    `json:"epoch"`
	Kind         string `json:"kind"`
	Text         string `json:"text"`
	Time         string `json:"time"`
	Source       string `json:"source"`
	DeliveryHash string `json:"delivery_hash,omitempty"`
	OperationID  string `json:"operation_id,omitempty"`
	ParentID     string `json:"parent_id,omitempty"`
	Task         string `json:"task,omitempty"`
}

type TurnPage struct {
	Through   int64  `json:"through"`
	NextAfter int64  `json:"next_after"`
	Items     []Turn `json:"items"`
}
