package vyosapi

import (
	"reflect"
	"testing"
)

func TestTable(t *testing.T) {
	for _, c := range []struct {
		name, text string
		want       []map[string]string
		ok         bool
	}{
		{"two rows", "A     B c\n----  ---\nx     y z\nlong  \n", []map[string]string{{"A": "x", "B c": "y z"}, {"A": "long", "B c": ""}}, true},
		{"no row", "A   B\n--  --\n", nil, true},
		{"lines before the table", "Warning: stale\n\nA   B\n--  --\n1   2\n\n", []map[string]string{{"A": "1", "B": "2"}}, true},
		{"a cell wider than its column", "A   B\n--  --\n1   2345 6\n", []map[string]string{{"A": "1", "B": "2345 6"}}, true},
		{"a row shorter than the table", "A   B\n--  --\n1\n", []map[string]string{{"A": "1", "B": ""}}, true},
		{"no rule", "A   B\n1   2\n", nil, false},
		{"a rule first", "--  --\n1   2\n", nil, false},
		{"nothing", "", nil, false},
	} {
		got, ok := Table(c.text)
		if ok != c.ok || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v %v, want %v %v", c.name, got, ok, c.want, c.ok)
		}
	}
}
