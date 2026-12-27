// Package rank generates sort keys for lists that people order by hand.
//
// Each item stores a key, and items sort by comparing keys byte by byte (Go's
// string comparison, or SQLite's default collation). To move an item, give it
// a key from Between its new neighbors: no other item changes.
//
// Keys are fractional indexes, as described in
// https://observablehq.com/@dgreensp/implementing-fractional-indexing. A key
// is an integer part, whose first character encodes its length, followed by
// an optional fraction. Adding at either end steps the integer part, so keys
// stay a few characters long as a list grows; inserting between two items
// extends the fraction.
package rank

import (
	"errors"
	"fmt"
	"strings"
)

// digits are base-62 digits in byte order.
const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// smallestInteger is the lowest integer part. It is never a whole key, so
// there is always room before any key.
var smallestInteger = "A" + strings.Repeat("0", 26)

var errExhausted = errors.New("rank: no more integer keys")

// Between returns a key that sorts after a and before b. An empty a means the
// start of the list and an empty b its end, so Between("", "") returns a
// list's first key. a must sort before b.
func Between(a, b string) (string, error) {
	if a != "" {
		if err := validate(a); err != nil {
			return "", err
		}
	}
	if b != "" {
		if err := validate(b); err != nil {
			return "", err
		}
	}
	if a != "" && b != "" && a >= b {
		return "", fmt.Errorf("rank: %q does not sort before %q", a, b)
	}

	switch {
	case a == "" && b == "":
		return "a0", nil

	case a == "":
		ib := b[:integerLen(b[0])]
		fb := b[len(ib):]
		if ib == smallestInteger {
			return ib + midpoint("", fb), nil
		}
		if fb != "" {
			return ib, nil
		}
		key, err := decrement(ib)
		if err != nil {
			return "", err
		}
		if key == smallestInteger {
			return key + midpoint("", ""), nil
		}
		return key, nil

	case b == "":
		ia := a[:integerLen(a[0])]
		key, err := increment(ia)
		if err != nil {
			return ia + midpoint(a[len(ia):], ""), nil
		}
		return key, nil
	}

	ia := a[:integerLen(a[0])]
	ib := b[:integerLen(b[0])]
	if ia == ib {
		return ia + midpoint(a[len(ia):], b[len(ib):]), nil
	}
	if key, err := increment(ia); err == nil && key < b {
		return key, nil
	}
	return ia + midpoint(a[len(ia):], ""), nil
}

// midpoint returns a fraction between fractions a and b, where an empty b
// means 1. Fractions never end in "0", so one always exists.
func midpoint(a, b string) string {
	if b != "" {
		// Keep the common prefix, treating missing digits of a as "0".
		n := 0
		for n < len(b) && digitAt(a, n) == b[n] {
			n++
		}
		if n > 0 {
			rest := ""
			if n < len(a) {
				rest = a[n:]
			}
			return b[:n] + midpoint(rest, b[n:])
		}
	}

	da := 0
	if a != "" {
		da = strings.IndexByte(digits, a[0])
	}
	db := len(digits)
	if b != "" {
		db = strings.IndexByte(digits, b[0])
	}
	if db-da > 1 {
		return string(digits[(da+db+1)/2])
	}
	// The first digits are adjacent.
	if len(b) > 1 {
		return b[:1]
	}
	rest := ""
	if a != "" {
		rest = a[1:]
	}
	return string(digits[da]) + midpoint(rest, "")
}

func digitAt(s string, i int) byte {
	if i < len(s) {
		return s[i]
	}
	return '0'
}

// integerLen returns the length of an integer part from its first character:
// "a".."z" start non-negative integers of 2..27 characters, "Z".."A" negative
// ones of 2..27 characters. It returns 0 for any other character.
func integerLen(head byte) int {
	switch {
	case head >= 'a' && head <= 'z':
		return int(head-'a') + 2
	case head >= 'A' && head <= 'Z':
		return int('Z'-head) + 2
	}
	return 0
}

func increment(x string) (string, error) {
	head, ds := x[0], []byte(x[1:])
	for i := len(ds) - 1; i >= 0; i-- {
		d := strings.IndexByte(digits, ds[i]) + 1
		if d < len(digits) {
			ds[i] = digits[d]
			return string(head) + string(ds), nil
		}
		ds[i] = '0'
	}
	// Every digit carried: move to the next length.
	switch head {
	case 'Z':
		return "a0", nil
	case 'z':
		return "", errExhausted
	}
	head++
	if head > 'a' {
		ds = append(ds, '0')
	} else {
		ds = ds[:len(ds)-1]
	}
	return string(head) + string(ds), nil
}

func decrement(x string) (string, error) {
	head, ds := x[0], []byte(x[1:])
	for i := len(ds) - 1; i >= 0; i-- {
		d := strings.IndexByte(digits, ds[i]) - 1
		if d >= 0 {
			ds[i] = digits[d]
			return string(head) + string(ds), nil
		}
		ds[i] = digits[len(digits)-1]
	}
	// Every digit borrowed: move to the previous length.
	switch head {
	case 'a':
		return "Zz", nil
	case 'A':
		return "", errExhausted
	}
	head--
	if head < 'Z' {
		ds = append(ds, digits[len(digits)-1])
	} else {
		ds = ds[:len(ds)-1]
	}
	return string(head) + string(ds), nil
}

// validate reports whether key is a key Between could have returned.
func validate(key string) error {
	n := integerLen(key[0])
	switch {
	case n == 0 || len(key) < n:
		return fmt.Errorf("rank: invalid key %q", key)
	case key == smallestInteger:
		return fmt.Errorf("rank: invalid key %q", key)
	case strings.HasSuffix(key[n:], "0"):
		return fmt.Errorf("rank: invalid key %q: fraction ends in 0", key)
	}
	for i := 1; i < len(key); i++ {
		if strings.IndexByte(digits, key[i]) < 0 {
			return fmt.Errorf("rank: invalid key %q", key)
		}
	}
	return nil
}
