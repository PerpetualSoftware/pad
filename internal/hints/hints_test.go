package hints

import (
	"reflect"
	"testing"
)

func TestNearest(t *testing.T) {
	itemVerbs := []string{"create", "list", "show", "update", "comment", "search", "edit", "star", "note", "decide"}

	cases := []struct {
		name  string
		input string
		cands []string
		max   int
		want  []string
	}{
		{
			name:  "transposition taks to tasks",
			input: "taks",
			cands: []string{"bugs", "tasks", "ideas"},
			max:   3,
			want:  []string{"tasks"},
		},
		{
			name:  "short typo lst to list",
			input: "lst",
			cands: itemVerbs,
			max:   3,
			want:  []string{"list"},
		},
		{
			name:  "version among item verbs gives none",
			input: "version",
			cands: itemVerbs,
			max:   3,
			want:  nil,
		},
		{
			name:  "ties keep candidate order",
			input: "cat",
			cands: []string{"bat", "hat", "mat", "rat"},
			max:   4,
			want:  []string{"bat", "hat", "mat", "rat"},
		},
		{
			name:  "cap respected",
			input: "cat",
			cands: []string{"bat", "hat", "mat", "rat"},
			max:   2,
			want:  []string{"bat", "hat"},
		},
		{
			name:  "case insensitive preserves candidate casing",
			input: "LST",
			cands: []string{"List", "Show"},
			max:   3,
			want:  []string{"List"},
		},
		{
			name:  "prefix match with two or more chars",
			input: "com",
			cands: []string{"create", "comment", "comments", "show"},
			max:   3,
			want:  []string{"comment", "comments"},
		},
		{
			name:  "single char does not prefix match long candidate",
			input: "c",
			cands: []string{"create", "comment"},
			max:   3,
			want:  nil,
		},
		{
			name:  "plural form matches singular and vice versa",
			input: "task",
			cands: []string{"tasks", "ideas"},
			max:   3,
			want:  []string{"tasks"},
		},
		{
			name:  "singular form matches from plural input",
			input: "tasks",
			cands: []string{"task", "idea"},
			max:   3,
			want:  []string{"task"},
		},
		{
			name:  "drops duplicate candidates",
			input: "lst",
			cands: []string{"list", "list", "List"},
			max:   3,
			want:  []string{"list"},
		},
		{
			name:  "empty input gives nil",
			input: "",
			cands: []string{"list", "show"},
			max:   3,
			want:  nil,
		},
		{
			name:  "closer distance ranks ahead of farther",
			input: "workpace",
			cands: []string{"workspaces", "workspace"},
			max:   3,
			want:  []string{"workspace", "workspaces"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Nearest(tc.input, tc.cands, tc.max)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Nearest(%q, %v, %d) = %v, want %v", tc.input, tc.cands, tc.max, got, tc.want)
			}
		})
	}
}
