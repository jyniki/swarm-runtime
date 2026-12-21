package scheduler

import (
	"slices"
	"testing"
)

func TestFairOrder(t *testing.T) {
	for _, tc := range []struct {
		last string
		busy map[string]int
		want []string
	}{
		{"", nil, []string{"d", "a", "b"}},
		{"b", nil, []string{"d", "a", "b"}},
		{"c", nil, []string{"d", "a", "b"}},
		{"d", nil, []string{"a", "b", "d"}},
		{"a", map[string]int{"b": 2, "a": 1}, []string{"d", "a", "b"}},
	} {
		got := FairOrder([]string{"d", "a", "b"}, tc.last, tc.busy)
		if !slices.Equal(got, tc.want) {
			t.Errorf("after %q: got %v, want %v", tc.last, got, tc.want)
		}
	}
}
