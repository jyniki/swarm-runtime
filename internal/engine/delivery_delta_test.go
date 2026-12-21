package engine

import (
	"context"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/internal/delivery"
)

func TestReviewDeltaRevalidatesArchivedDelivery(t *testing.T) {
	c, q := goalDemo(t)
	en := start(t, c)
	r, err := en.create(context.Background(), q, "review-delta")
	must(t, err)
	r = waitFor(t, en, r.ID, "ready")
	original, err := deliveryView(t.Context(), r, httptest.NewRequest("GET", "/", nil))
	must(t, err)
	integration := r.latest("@integration")
	r.archivePlan("user_revision")
	r.Goal.Revision++
	r.Revision++
	r.Epoch++
	r.Goal.Reset(time.Now())
	previous := previousDelivery(r)
	if previous == nil || previous["hash"] != original["hash"] || previous["revision"] != original["revision"] {
		t.Fatal("previous delivery is not bound to the reviewed version")
	}
	for _, file := range original["files"].([]object) {
		if previous["files"].(map[string]string)[file["path"].(string)] != file["patch_hash"] || file["patch_hash"] != digest([]byte(file["diff"].(string))) {
			t.Fatal("different file hashes between current and archived views")
		}
	}
	if r.Goal.Verified || r.Goal.DeliveryHash != "" || r.Goal.Revision != 2 {
		t.Fatal("read changed the active goal")
	}
	h := &r.Goal.History[0]
	h.Run = "other"
	if previousDelivery(r) != nil {
		t.Fatal("unrelated history returned")
	}
	h.Run = r.ID
	h.Evidence[0].Status = "failed"
	if previousDelivery(r) != nil {
		t.Fatal("unverified history returned")
	}
	h.Evidence[0].Status = "passed"
	must(t, os.WriteFile(integration.Result.Patch, []byte("changed"), 0600))
	if previousDelivery(r) != nil {
		t.Fatal("tampered patch returned")
	}
}

func TestReviewDeltaStableFileBoundaries(t *testing.T) {
	one := "diff --git a/A b/A\n@@ -0,0 +1 @@\n+text\n"
	two := "diff --git a/B b/B\nGIT binary patch\n"
	parts := delivery.Parts([]byte(one + two))
	if len(parts) != 2 || string(parts[0]) != one || string(parts[1]) != two {
		t.Fatal("new files must not affect the digest of preceding files")
	}
	if binary, _ := delivery.PreviewLimits(parts[1]); !binary {
		t.Fatal("binary patch presented as text")
	}
}
