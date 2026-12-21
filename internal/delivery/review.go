package delivery

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Keep the trailing newline with its file. Adding another file to the patch
// must not make the previously last file look modified.
func Parts(patch []byte) [][]byte {
	var parts [][]byte
	for len(patch) > 0 {
		n := bytes.Index(patch, []byte("\ndiff --git ")) + 1
		if n == 0 {
			n = len(patch)
		}
		parts = append(parts, patch[:n])
		patch = patch[n:]
	}
	return parts
}

func PreviewLimits(part []byte) (binary, omitted bool) {
	return bytes.Contains(part, []byte("\nGIT binary patch\n")), len(part) > 512<<10
}

type Note struct {
	Path string `json:"path"`
	Line string `json:"line"`
	Row  int    `json:"row"`
	Text string `json:"text"`
}

func Matches(patch []byte, files []string, notes []Note) bool {
	if len(notes) == 0 {
		return false
	}
	parts := Parts(patch)
	if len(parts) != len(files) {
		return false
	}
	index := map[string]int{}
	for i, path := range files {
		index[path] = i
	}
	if len(index) != len(parts) {
		return false
	}
	wanted := map[int]map[int]string{}
	for _, note := range notes {
		i, ok := index[note.Path]
		if !ok || note.Row < 0 || note.Line == "" || strings.TrimSpace(note.Text) == "" {
			return false
		}
		if wanted[i] == nil {
			wanted[i] = map[int]string{}
		}
		if wanted[i][note.Row] != "" {
			return false
		}
		wanted[i][note.Row] = note.Line
	}
	for i, rows := range wanted {
		binary, omitted := PreviewLimits(parts[i])
		if binary || omitted || !utf8.Valid(parts[i]) || !matchReviewRows(parts[i], rows) {
			return false
		}
	}
	return true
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
