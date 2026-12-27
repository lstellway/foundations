// Package pagination implements the paging conventions that every List
// method follows (AIP-158): page sizes, and page tokens that resume a list
// where the previous page ended.
//
// A page token holds the sort key of the last record on its page. It is
// sealed with a server key, so callers cannot read or forge it, and bound to
// the request that produced it: a token only works with the same resource,
// parent, filter and order. That lets the format change freely, and stops a
// token from carrying one list's position into another.
package pagination

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"

	"google.golang.org/protobuf/proto"

	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/listing"
)

const (
	DefaultPageSize = 50
	MaxPageSize     = 1000

	// KeySize is the length of a Pager key in bytes.
	KeySize = 32

	tokenVersion byte = 1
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

// NewKey returns a new random Pager key. Keep it for as long as page tokens
// should keep working: tokens sealed with another key are rejected.
func NewKey() []byte {
	key := make([]byte, KeySize)
	rand.Read(key) // Never fails.
	return key
}

// Pager reads requests' paging fields and writes page tokens.
type Pager struct {
	aead cipher.AEAD
}

// NewPager returns a Pager that seals tokens with key, which must be KeySize
// bytes.
func NewPager(key []byte) (*Pager, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("pagination: key is %d bytes, want %d", len(key), KeySize)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Pager{aead: aead}, nil
}

// Request is what every List request has besides its parent.
type Request interface {
	GetFilter() string
	GetOrderBy() string
	GetPageSize() int32
	GetPageToken() string
}

// List is a parsed List request. Pass Query to storage, then hand what it
// returns to Page.
type List struct {
	// Query is what to fetch. Its Limit is one more than the page size, so
	// that Page can tell whether another page follows.
	Query listing.Query

	pager *Pager
	scope []byte
	size  int
}

// Parse reads req's filter, order_by, page size and page token against s.
// parent is what the list is confined to (the parent resource, or for a
// list without one, whatever scopes it, such as the caller); a token only
// resumes a list with the same parent, filter and order.
func (p *Pager) Parse(s *listing.Schema, parent string, req Request) (*List, error) {
	size, err := PageSize(req.GetPageSize())
	if err != nil {
		return nil, err
	}
	filter, err := s.ParseFilter(req.GetFilter())
	if err != nil {
		return nil, err
	}
	order, err := s.ParseOrderBy(req.GetOrderBy())
	if err != nil {
		return nil, err
	}
	l := &List{
		Query: listing.Query{Filter: filter, Order: order, Limit: size + 1},
		pager: p,
		size:  size,
	}
	// The filter as written, not as parsed, so that it binds the token
	// however a service later rewrites it.
	l.scope = scope(s.Resource(), parent, req.GetFilter(), l.Query.OrderString())
	if token := req.GetPageToken(); token != "" {
		if l.Query.After, err = p.open(l, token); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// scope identifies a list; a token works only in the list it came from.
func scope(parts ...string) []byte {
	h := sha256.New()
	for _, part := range parts {
		fmt.Fprintf(h, "%d:%s;", len(part), part) // Length-prefixed: unambiguous.
	}
	return h.Sum(nil)
}

var errBadToken = errs.New(errs.InvalidArgument,
	"invalid page_token: pass next_page_token from the previous page, with the same parent, filter and order_by")

func (p *Pager) open(l *List, token string) ([]listing.Value, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	n := p.aead.NonceSize()
	if err != nil || len(raw) < 1+n || raw[0] != tokenVersion {
		return nil, errBadToken
	}
	plain, err := p.aead.Open(nil, raw[1:1+n], raw[1+n:], l.scope)
	if err != nil {
		return nil, errBadToken
	}
	key, err := l.Query.DecodeKey(plain)
	if err != nil {
		return nil, errBadToken
	}
	return key, nil
}

func (p *Pager) seal(l *List, key []listing.Value) string {
	nonce := make([]byte, p.aead.NonceSize())
	rand.Read(nonce) // Never fails.
	out := append([]byte{tokenVersion}, nonce...)
	out = p.aead.Seal(out, nonce, l.Query.EncodeKey(key), l.scope)
	return base64.RawURLEncoding.EncodeToString(out)
}

// Page trims records, fetched with l.Query, to one page and returns the
// token for the next page ("" when this is the last page).
func Page[T proto.Message](l *List, records []T) ([]T, string) {
	if len(records) <= l.size {
		return records, ""
	}
	records = records[:l.size]
	return records, l.pager.seal(l, l.Query.SortKey(records[l.size-1]))
}
