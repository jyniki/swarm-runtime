package engine

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"
)

const reviewHeader = "审查意见 · 计划 v"

type reviewNote struct {
	Path string `json:"path"`
	Line string `json:"line"`
	Row  int    `json:"row"`
	Text string `json:"text"`
}

// A submitted line reference binds both the row in the immutable Git patch
// and the signed line number in the old/new file. Do not guess from a filename.
func validateReviewFeedback(r *Run, cmd Command) error {
	if !strings.HasPrefix(cmd.Value, reviewHeader) {
		return nil
	}
	bad := errors.New("stale or invalid review anchor")
	raw, ok := strings.CutPrefix(cmd.Value, reviewHeader+strconv.Itoa(r.Revision)+"\n")
	var notes []reviewNote
	if !ok || r.Goal == nil || cmd.Task == "" || cmd.Task != r.Goal.DeliveryHash || decode([]byte(raw), &notes) != nil || len(notes) == 0 {
		return bad
	}
	a := r.latest("@integration")
	if a == nil || a.Result.Hash != cmd.Task {
		return bad
	}
	patch, err := loadPatch(a.Result.Patch, cmd.Task)
	if err != nil {
		return bad
	}
	parts := reviewParts(patch)
	if len(parts) != len(a.Result.Files) {
		return bad
	}
	index := map[string]int{}
	for i, path := range a.Result.Files {
		index[path] = i
	}
	if len(index) != len(parts) {
		return bad
	}
	wanted := map[int]map[int]string{}
	for _, note := range notes {
		i, ok := index[note.Path]
		if !ok || note.Row < 0 || note.Line == "" || strings.TrimSpace(note.Text) == "" {
			return bad
		}
		if wanted[i] == nil {
			wanted[i] = map[int]string{}
		}
		if wanted[i][note.Row] != "" {
			return bad
		}
		wanted[i][note.Row] = note.Line
	}
	for i, rows := range wanted {
		binary, omitted := previewLimits(parts[i])
		if binary || omitted || !utf8.Valid(parts[i]) || !matchReviewRows(parts[i], rows) {
			return bad
		}
	}
	return nil
}

func matchReviewRows(part []byte, rows map[int]string) bool {
	before, after := -1, -1
	for i, raw := range bytes.Split(part, []byte{'\n'}) {
		if bytes.HasPrefix(raw, []byte("@@ ")) {
			fields := bytes.Fields(raw)
			if len(fields) < 4 || fields[1][0] != '-' || fields[2][0] != '+' {
				return false
			}
			start := func(raw []byte) int {
				value, _, _ := strings.Cut(string(raw[1:]), ",")
				n, err := strconv.Atoi(value)
				if err != nil {
					return -1
				}
				return n
			}
			before, after = start(fields[1]), start(fields[2])
			continue
		}
		if before < 0 || after < 0 || len(raw) == 0 {
			continue
		}
		expected := rows[i]
		switch raw[0] {
		case '-':
			if expected != "" && expected != "-"+strconv.Itoa(before) {
				return false
			}
			before++
		case '+', ' ':
			if expected != "" && expected != "+"+strconv.Itoa(after) {
				return false
			}
			after++
			if raw[0] == ' ' {
				before++
			}
		default:
			continue
		}
		delete(rows, i)
	}
	return len(rows) == 0
}
