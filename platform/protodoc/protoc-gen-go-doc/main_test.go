package main

import "testing"

func TestClean(t *testing.T) {
	tests := []struct{ raw, want string }{
		{"", ""},
		{" Short summary.\n", "Short summary."},
		{" Resource name, in the form\n \"users/{user}\".\n", `Resource name, in the form "users/{user}".`},
		{
			" Where the issue is.\n (-- api-linter: core::0216::synonyms=disabled\n     aip.dev/not-precedent: Reason. --)\n",
			"Where the issue is.",
		},
		{" First.\n\n Second\n line.\n", "First.\n\nSecond line."},
		{" (-- api-linter: rule=disabled --)\n", ""},
		{" Before. (-- note --) After.\n", "Before. After."},
	}
	for _, tt := range tests {
		if got := clean(tt.raw); got != tt.want {
			t.Errorf("clean(%q) = %q, want %q", tt.raw, got, tt.want)
		}
	}
}
