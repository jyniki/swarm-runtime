package delivery

import "testing"

func TestReviewAnchors(t *testing.T) {
	patch := []byte("diff --git a/file b/file\n@@ -4,1 +8,1 @@\n-old\n+new\n")
	notes := []Note{{Path: "file", Line: "-4", Row: 2, Text: "before"}, {Path: "file", Line: "+8", Row: 3, Text: "after"}}
	if !Matches(patch, []string{"file"}, notes) {
		t.Fatal("valid rows rejected")
	}
	notes[0].Line = "+4"
	if Matches(patch, []string{"file"}, notes) {
		t.Fatal("stale reference accepted")
	}
}
