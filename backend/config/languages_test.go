package config

import (
	"slices"
	"testing"
)

func TestLanguageAliases(t *testing.T) {
	if err := Load("../../config.json"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		input, want string
		selected    []string
	}{
		{" Shell / Bash ", "Shell / Bash", []string{"bash", "sh", "shell", "shell / bash"}},
		{"Py", "Python", []string{"py", "python"}},
		{"Cxx", "C++", []string{"c++", "cpp", "cxx"}},
		{"C / C++", "", []string{"c", "c++", "cpp", "cxx"}},
		{"custom", "", []string{"custom"}},
	} {
		got := ExpandLanguages([]string{tc.input})
		slices.Sort(got)
		if hint := HintLabel(tc.input); hint != tc.want || !slices.Equal(got, tc.selected) {
			t.Errorf("%q hint %q matches %q, want %q %q", tc.input, hint, got, tc.want, tc.selected)
		}
	}
	// Filter aliases must not increase the number of remote searches.
	searches := GetGitHubLanguages()
	if !slices.Contains(searches, "Bash") || !slices.Contains(searches, "C++") || slices.Contains(searches, "cxx") || slices.Contains(searches, "golang") {
		t.Errorf("GitHub searches %q", searches)
	}
}
