package pagination

import (
	"slices"
	"testing"

	"github.com/lstellway/foundations/platform/errs"
)

func TestPageSize(t *testing.T) {
	tests := []struct {
		in   int32
		want int
	}{{0, DefaultPageSize}, {1, 1}, {MaxPageSize, MaxPageSize}, {MaxPageSize + 1, MaxPageSize}}
	for _, tt := range tests {
		got, err := PageSize(tt.in)
		if err != nil || got != tt.want {
			t.Errorf("PageSize(%d) = %d, %v; want %d", tt.in, got, err, tt.want)
		}
	}
	if _, err := PageSize(-1); errs.CodeOf(err) != errs.InvalidArgument {
		t.Errorf("PageSize(-1) error = %v, want invalid_argument", err)
	}
}

func TestTokenRoundTrip(t *testing.T) {
	cursor := "projects/0193-abc"
	got, err := DecodeToken(EncodeToken(cursor))
	if err != nil || got != cursor {
		t.Errorf("round trip = %q, %v; want %q", got, err, cursor)
	}
	if got, err := DecodeToken(""); err != nil || got != "" {
		t.Errorf("DecodeToken(\"\") = %q, %v", got, err)
	}
}

func TestDecodeTokenRejectsGarbage(t *testing.T) {
	for _, token := range []string{"!!!", "bm9wZQ" /* "nope": no version prefix */, EncodeToken("")} {
		if _, err := DecodeToken(token); errs.CodeOf(err) != errs.InvalidArgument {
			t.Errorf("DecodeToken(%q) error = %v, want invalid_argument", token, err)
		}
	}
}

func TestPage(t *testing.T) {
	id := func(s string) string { return s }

	items, next := Page([]string{"a", "b", "c"}, 2, id)
	if !slices.Equal(items, []string{"a", "b"}) || next != EncodeToken("b") {
		t.Errorf("Page() = %v, %q", items, next)
	}

	items, next = Page([]string{"a", "b"}, 2, id)
	if !slices.Equal(items, []string{"a", "b"}) || next != "" {
		t.Errorf("last Page() = %v, %q", items, next)
	}
}
