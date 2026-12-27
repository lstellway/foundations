package rank

import (
	"math/rand/v2"
	"slices"
	"testing"
)

func TestBetween(t *testing.T) {
	tests := []struct {
		a, b, want string
	}{
		{"", "", "a0"},
		{"a0", "", "a1"},
		{"a1", "", "a2"},
		{"", "a0", "Zz"},
		{"a0", "a1", "a0V"},
		{"a1", "a2", "a1V"},
		{"a0V", "a1", "a0l"},
		{"Zz", "a0", "ZzV"},
		{"Zz", "a1", "a0"},
		{"", "Y00", "Xzzz"},
		{"bzz", "", "c000"},
		{"a0", "a0V", "a0G"},
		{"a0", "a0G", "a08"},
		{"b125", "b129", "b127"},
		{"a0", "a1V", "a1"},
		{"Zz", "a01", "a0"},
		{"", "a0V", "a0"},
		{"", "b999", "b99"},
		{"az", "", "b00"},
		{"Yzz", "", "Z0"},
		{"a0", "a00V", "a00G"}, // missing digits of a count as "0"
		{"a0", "a01", "a00V"},
	}
	for _, tt := range tests {
		got, err := Between(tt.a, tt.b)
		if err != nil {
			t.Errorf("Between(%q, %q): %v", tt.a, tt.b, err)
			continue
		}
		if got != tt.want {
			t.Errorf("Between(%q, %q) = %q, want %q", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestBetweenErrors(t *testing.T) {
	tests := []struct{ a, b string }{
		{"a1", "a0"},                          // out of order
		{"a0", "a0"},                          // equal
		{"a00", ""},                           // fraction ends in 0
		{"a", ""},                             // integer part too short
		{"0", ""},                             // bad head
		{"a!", ""},                            // bad digit
		{"", smallestInteger},                 // reserved
		{smallestInteger, "a0"},               // reserved
		{"", "a0" + "\x00"},                   // bad digit
		{"a1", "a0V"},                         // out of order across lengths
		{"zzzzzzzzzzzzzzzzzzzzzzzzzzz", "a0"}, // out of order
	}
	for _, tt := range tests {
		if got, err := Between(tt.a, tt.b); err == nil {
			t.Errorf("Between(%q, %q) = %q, want error", tt.a, tt.b, got)
		}
	}
}

// TestRandomInserts inserts keys at random places and checks that each
// lands strictly between its neighbors and is itself a valid key.
func TestRandomInserts(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	var keys []string
	for range 5000 {
		i := r.IntN(len(keys) + 1)
		var a, b string
		if i > 0 {
			a = keys[i-1]
		}
		if i < len(keys) {
			b = keys[i]
		}
		key, err := Between(a, b)
		if err != nil {
			t.Fatalf("Between(%q, %q): %v", a, b, err)
		}
		if (a != "" && key <= a) || (b != "" && key >= b) {
			t.Fatalf("Between(%q, %q) = %q, not between", a, b, key)
		}
		if err := validate(key); err != nil {
			t.Fatal(err)
		}
		keys = slices.Insert(keys, i, key)
	}
}

// TestEndsStayShort checks that adding at either end keeps keys short.
func TestEndsStayShort(t *testing.T) {
	last, first := "", ""
	for range 100_000 {
		var err error
		if last, err = Between(last, ""); err != nil {
			t.Fatal(err)
		}
		if first, err = Between("", first); err != nil {
			t.Fatal(err)
		}
	}
	if len(last) > 4 || len(first) > 4 {
		t.Errorf("after 100,000 appends and prepends: last = %q, first = %q; want at most 4 characters", last, first)
	}
}

// TestRepeatedInsertAfterFirst checks growth in the worst common case:
// always inserting at the same spot.
func TestRepeatedInsertAfterFirst(t *testing.T) {
	first, _ := Between("", "")
	next, _ := Between(first, "")
	for range 1000 {
		key, err := Between(first, next)
		if err != nil {
			t.Fatal(err)
		}
		next = key
	}
	if len(next) > 200 {
		t.Errorf("key grew to %d characters", len(next))
	}
}
