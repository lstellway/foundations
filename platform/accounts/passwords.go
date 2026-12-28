package accounts

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/lstellway/foundations/platform/errs"
)

// Password length limits, in characters. Length is what makes a password
// hard to guess, so there are no rules about which characters it holds.
// Pages show the minimum next to password fields.
const (
	MinPasswordLength = 12
	MaxPasswordLength = 256
)

// checkPassword fails if password is too short or too long to set.
func checkPassword(password string) error {
	switch n := utf8.RuneCountInString(password); {
	case n < MinPasswordLength:
		return errs.New(errs.InvalidArgument, "password must be at least %d characters", MinPasswordLength)
	case n > MaxPasswordLength:
		return errs.New(errs.InvalidArgument, "password must be at most %d characters", MaxPasswordLength)
	}
	return nil
}

// argonParams are argon2id's cost settings.
type argonParams struct {
	time    uint32 // passes over memory
	memory  uint32 // KiB
	threads uint8
}

// defaultArgon is the second recommended setting of RFC 9106, section 4.
var defaultArgon = argonParams{time: 3, memory: 64 * 1024, threads: 4}

const (
	saltLen = 16
	keyLen  = 32
)

// hasher hashes passwords with argon2id and checks them. It runs at most
// one hash per CPU at a time, so a burst of sign-ins cannot exhaust memory.
type hasher struct {
	params argonParams
	slots  chan struct{}
	runs   atomic.Int64 // How many hashes it has computed, for tests.

	dummyOnce sync.Once
	dummy     string
}

func newHasher(params argonParams) *hasher {
	return &hasher{params: params, slots: make(chan struct{}, runtime.NumCPU())}
}

// key runs argon2id with params, waiting for a free slot first.
func (h *hasher) key(ctx context.Context, p argonParams, password string, salt []byte) ([]byte, error) {
	select {
	case h.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-h.slots }()
	h.runs.Add(1)
	return argon2.IDKey([]byte(password), salt, p.time, p.memory, p.threads, keyLen), nil
}

// hash returns password's hash in PHC string format, which records its
// settings so they can change later.
func (h *hasher) hash(ctx context.Context, password string) (string, error) {
	salt := make([]byte, saltLen)
	rand.Read(salt)
	key, err := h.key(ctx, h.params, password, salt)
	if err != nil {
		return "", err
	}
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version,
		h.params.memory, h.params.time, h.params.threads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// verify reports whether password matches encoded, and whether encoded was
// made with other settings than the current ones and should be replaced.
// An empty encoded, for a user with no password or no user at all, is
// checked against a made-up hash so that it takes as long and fails.
func (h *hasher) verify(ctx context.Context, encoded, password string) (ok, stale bool, err error) {
	if encoded == "" {
		h.dummyOnce.Do(func() {
			h.dummy, err = h.hash(ctx, rand.Text())
		})
		if err != nil {
			return false, false, err
		}
		_, _, err = h.verify(ctx, h.dummy, password)
		return false, false, err
	}
	p, salt, want, err := parsePHC(encoded)
	if err != nil {
		return false, false, err
	}
	got, err := h.key(ctx, p, password, salt)
	if err != nil {
		return false, false, err
	}
	return subtle.ConstantTimeCompare(got, want) == 1, p != h.params, nil
}

// parsePHC reads a hash made by hasher.hash.
func parsePHC(encoded string) (argonParams, []byte, []byte, error) {
	var p argonParams
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return p, nil, nil, fmt.Errorf("password hash: not argon2id")
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return p, nil, nil, fmt.Errorf("password hash: unsupported version %q", parts[2])
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.memory, &p.time, &p.threads); err != nil {
		return p, nil, nil, fmt.Errorf("password hash: bad settings %q: %w", parts[3], err)
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return p, nil, nil, fmt.Errorf("password hash: bad salt: %w", err)
	}
	key, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return p, nil, nil, fmt.Errorf("password hash: bad key: %w", err)
	}
	return p, salt, key, nil
}
