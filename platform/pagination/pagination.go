// Package pagination implements the page size and page token conventions that
// every List method follows.
//
// Pages are keyed by a cursor: the sort key of the last item on the previous
// page. Tokens are opaque to callers so the encoding can change later.
package pagination

import (
	"encoding/base64"
	"strings"

	"github.com/lstellway/foundations/platform/errs"
)

const (
	DefaultPageSize = 50
	MaxPageSize     = 1000

	tokenVersion = "v1:"
)

// PageSize turns a requested page size into the number of items to return:
// 0 means DefaultPageSize, and anything above MaxPageSize is capped.
func PageSize(requested int32) (int, error) {
	switch {
	case requested < 0:
		return 0, errs.New(errs.InvalidArgument, "page_size must not be negative")
	case requested == 0:
		return DefaultPageSize, nil
	case requested > MaxPageSize:
		return MaxPageSize, nil
	default:
		return int(requested), nil
	}
}

// EncodeToken returns the page token for a page that starts after cursor.
func EncodeToken(cursor string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(tokenVersion + cursor))
}

// DecodeToken returns the cursor in a page token. An empty token means the
// first page and decodes to an empty cursor.
func DecodeToken(token string) (string, error) {
	if token == "" {
		return "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return "", errs.New(errs.InvalidArgument, "invalid page_token")
	}
	cursor, ok := strings.CutPrefix(string(raw), tokenVersion)
	if !ok || cursor == "" {
		return "", errs.New(errs.InvalidArgument, "invalid page_token")
	}
	return cursor, nil
}

// Page trims items, fetched with a limit of size+1, to one page and returns
// the token for the next page ("" when this is the last page). cursor returns
// the sort key of an item.
func Page[T any](items []T, size int, cursor func(T) string) ([]T, string) {
	if len(items) <= size {
		return items, ""
	}
	items = items[:size]
	return items, EncodeToken(cursor(items[size-1]))
}
