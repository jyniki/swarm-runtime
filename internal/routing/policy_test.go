package routing

import "testing"

func TestPinnedGateway(t *testing.T) {
	const local = "http://127.0.0.1:3425/v1"
	if err := ValidateGateway(local, ControllerGroup, WorkerGroup); err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"https://example.org/v1", local + "?proxy=1", "http://user@localhost/v1", local + "/models"} {
		if ValidateGateway(addr, ControllerGroup, WorkerGroup) == nil {
			t.Error(addr)
		}
	}
	if ValidateGateway(local, WorkerGroup, ControllerGroup) == nil {
		t.Error("accepted reversed groups")
	}
}
