package vyosapi

import "strings"

// Table reads a table as the router's commands print it: a line of column
// titles, a rule of dashes that gives the columns' places, and a line per
// row. ok is false when the text holds no such table.
func Table(text string) (rows []map[string]string, ok bool) {
	lines := strings.Split(text, "\n")
	rule := -1
	for i, line := range lines {
		if i > 0 && strings.Contains(line, "-") && strings.Trim(line, "- ") == "" && strings.TrimSpace(lines[i-1]) != "" {
			rule = i
			break
		}
	}
	if rule < 0 {
		return nil, false
	}
	var starts []int
	for i := 0; i < len(lines[rule]); i++ {
		if lines[rule][i] == '-' && (i == 0 || lines[rule][i-1] != '-') {
			starts = append(starts, i)
		}
	}
	// cell is what line holds in the column: up to where the next begins.
	cell := func(line string, column int) string {
		from, to := starts[column], len(line)
		if column+1 < len(starts) {
			to = min(to, starts[column+1])
		}
		if from >= to {
			return ""
		}
		return strings.TrimSpace(line[from:to])
	}
	for _, line := range lines[rule+1:] {
		if strings.TrimSpace(line) == "" {
			break
		}
		row := make(map[string]string, len(starts))
		for column := range starts {
			row[cell(lines[rule-1], column)] = cell(line, column)
		}
		rows = append(rows, row)
	}
	return rows, true
}
