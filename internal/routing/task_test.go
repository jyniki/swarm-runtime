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
		{Work{Goal: strings.Repeat("a", 2044)}, "low", "bounded"},
		{Work{Goal: strings.Repeat("a", 2045)}, "high", "complex_goal"},
		{Work{Goal: strings.Repeat("验", 511)}, "low", "bounded"},
		{Work{Goal: strings.Repeat("验", 511), Acceptance: "test"}, "high", "complex_goal"},
		{Work{Goal: strings.Repeat("验", 4095) + "a"}, "max", "wide_scope"},
		{Work{Goal: "解释这个返回值"}, "low", "bounded"},
		{Work{Goal: "解释这个返回值", Acceptance: "对照测试结果"}, "medium", "acceptance"},
		{Work{Goal: "Rename a local flag", Acceptance: strings.Repeat("check the single exported field and its default value. ", 12), Writes: 1}, "medium", "acceptance"},
		{Work{Goal: "解释原因" + strings.Repeat(" ", 4096) + "不改文件"}, "low", "bounded"},
		{Work{Goal: "合并四组有序结果并核对每组版本", Dependencies: 4}, "max", "wide_scope"},
		{Work{Goal: "解析输入", Dependencies: 1}, "high", "dependencies"},
		{Work{Goal: "解析输入", Writes: 2}, "high", "cross_file"},
		{Work{Goal: "解析输入", Writes: 5}, "max", "wide_scope"},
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
