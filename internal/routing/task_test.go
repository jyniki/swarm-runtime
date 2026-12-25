package routing

import (
	"strings"
	"testing"
)

func TestTaskEffortUsesWorkNotIdentity(t *testing.T) {
	for _, tc := range []struct {
		facts          Work
		target, reason string
	}{
		{Work{Goal: "解释这个返回值"}, "low", "bounded"},
		{Work{Goal: "解释这个返回值", Acceptance: "对照测试结果"}, "medium", "acceptance"},
		{Work{Goal: "解析输入", Dependencies: 1}, "high", "dependencies"},
		{Work{Goal: "解析输入", Writes: 2}, "high", "cross_file"},
		{Work{Goal: "解析输入", Writes: 5}, "xhigh", "wide_scope"},
		{Work{Goal: "解析输入", Candidate: true}, "high", "candidate"},
		{Work{Goal: "解析输入", Revision: 2}, "high", "revision"},
		{Work{Goal: strings.Repeat("核对边界条件。", 200)}, "high", "complex_goal"},
	} {
		got := Assess(tc.facts)
		if got.Target != tc.target || got.Reason != tc.reason || !ValidAssessment(got.Target, got.Reason) {
			t.Errorf("%s: %+v", tc.reason, got)
		}
	}
	if ValidAssessment("high", "bounded") || ValidAssessment("low", "anything") || ValidAssessment("", "") {
		t.Error("inconsistent assessment")
	}
}
