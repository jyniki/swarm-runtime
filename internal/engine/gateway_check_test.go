package engine

import (
	"encoding/json"
	"testing"
)

func TestGatewayReportRequiresBothRoutesAndFaultCoverage(t *testing.T) {
	var rows []object
	for _, route := range [][3]string{{"group/swarm-controller", "/v1/responses", "gpt-6.3-astra"}, {"group/swarm-worker", "/v1/chat/completions", "deepseek-flash"}} {
		for i, scenario := range []string{"control", "control", "control", "control", "classifier_503", "classifier_empty", "classifier_invalid", "classifier_out_of_range", "classifier_503", "classifier_empty", "classifier_invalid", "classifier_out_of_range"} {
			row := object{"group": route[0], "endpoint": route[1], "model": "unknown", "http": 503, "gateway": "magpie 0.1.1", "scenario": scenario, "stream": i >= 8, "target": nil, "sent": "unknown", "requested": "high", "classifier_calls": 2, "generation_calls": 0, "classifier_receipts": 0, "passed": true, "failure": nil}
			if i < 4 {
				level := []string{"low", "medium", "high", "xhigh"}[i]
				row["target"], row["sent"], row["model"], row["http"] = level, level, route[2], 200
				row["classifier_calls"], row["classifier_receipts"], row["generation_calls"] = 1, 1, 1
			}
			rows = append(rows, row)
		}
	}
	report := object{"models": "synthetic", "passed": true, "failures": []string{}, "offline_routing": rows}
	valid := func(exit int) bool {
		b, e := json.Marshal(report)
		must(t, e)
		return parseGatewayReport(b, exit) != nil
	}
	if !valid(0) || valid(1) {
		t.Fatal("inconsistent exit status accepted or complete report rejected")
	}
	for _, tc := range []struct {
		i     int
		field string
		value any
	}{{0, "classifier_receipts", 0}, {2, "sent", "minimal"}, {12, "model", "other"}, {17, "generation_calls", 1}, {23, "stream", false}, {20, "gateway", "magpie 0.1.2"}, {5, "scenario", "classifier_503"}, {3, "target", "low"}, {22, "passed", false}, {7, "http", 200}, {8, "classifier_calls", 0}} {
		row := rows[tc.i]
		prior := row[tc.field]
		row[tc.field] = tc.value
		if valid(0) {
			t.Errorf("accepted invalid %s on row %d", tc.field, tc.i)
		}
		row[tc.field] = prior
		delete(row, tc.field)
		if valid(0) {
			t.Errorf("accepted missing %s on row %d", tc.field, tc.i)
		}
		row[tc.field] = prior
	}
	report["offline_routing"] = rows[:23]
	if valid(0) {
		t.Fatal("incomplete coverage accepted")
	}
}
