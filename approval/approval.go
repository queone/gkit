// Package approval builds, asks for, and checks approval requests that nod
// signs after the person approves them with Touch ID or the login password.
//
// nod owns the request format; this package follows formats v1,
// nod-request-v1, and v2, nod-request-v2, which nod's spec/request-v1.md and
// spec/request-v2.md define. v2 adds a signed finding, the caller's own reason
// for asking, which nod v0.8.0 and later show apart from the agent's words. A
// caller builds a Request with NewRequest or NewRequestV2, gets nod's signature
// with Ask under its own deadline, and acts
// only when Check accepts the signature, the request, its expiry, the
// expected action, repo, target, and scope, and a one-time value (nonce) that
// no earlier approval used.
//
// A v1 signature proves that nod's signed app got Touch ID or the login
// password for the request's headline, which nod builds from the action and
// repo only. Only code signed with the Director's Developer ID team and
// carrying nod's provisioning profile can use nod's key. It does not prove
// that the person read the target: a caller can run nod approve itself, and
// the request fields then print to that caller's terminal. Treat an approval
// as proof of approval for the headline only.
package approval

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"time"
	"unicode"
	"unicode/utf8"
)

// Format is request format v1, which NewRequest builds.
const Format = "nod-request-v1"

// FormatV2 is request format v2, which NewRequestV2 builds.
const FormatV2 = "nod-request-v2"

// messagePrefix comes before v1 request bytes in every signed message, and
// messagePrefixV2 before v2 ones, so a request signature is valid for no
// other use of the key and for no other format.
const (
	messagePrefix   = Format + "\n"
	messagePrefixV2 = FormatV2 + "\n"
)

// Limits from formats v1 and v2.
const (
	maxLifetime  = 15 * time.Minute // expires_at is at most this long after issued_at
	maxClockSkew = 60 * time.Second // issued_at is at most this far ahead of the checker's clock; nod uses the same limit
	nonceBytes   = 16               // nonce length NewRequest makes
	minNonce     = 16
	maxNonce     = 64
	maxReason    = 1024
	maxFinding   = 1024
	maxTarget    = 4096
	timeLayout   = "2006-01-02T15:04:05Z"
)

// Action is what a request asks the person to approve.
type Action string

// The four v1 actions. nod builds its prompt headline from the action and
// the repo only.
const (
	RunCommand  Action = "run-command"
	Release     Action = "release"
	ReadSecret  Action = "read-secret"
	WriteSecret Action = "write-secret"
)

// Errors that Check returns, each wrapped with the reason.
var (
	ErrBadSignature   = errors.New("approval signature does not verify")
	ErrInvalidRequest = errors.New("invalid approval request")
	ErrExpired        = errors.New("approval request expired")
	ErrMismatch       = errors.New("approval request does not match the expected action")
	ErrReplayed       = errors.New("approval request nonce was already used")
)

// Request is one v1 or v2 approval request. Every value is a string, and the
// fields follow canonical key order, so Bytes encodes them in that order.
// Finding is nil in v1, which has no finding key, and set in v2, which always
// has one, even when it is empty.
type Request struct {
	Action    Action  `json:"action"`
	ExpiresAt string  `json:"expires_at"`
	Finding   *string `json:"finding,omitempty"`
	Format    string  `json:"format"`
	IssuedAt  string  `json:"issued_at"`
	Nonce     string  `json:"nonce"`
	Reason    string  `json:"reason"`
	Repo      string  `json:"repo"`
	Scope     string  `json:"scope"`
	Target    string  `json:"target"`
}

// Expect is what the caller intends to allow; Check requires each field to
// equal the request's.
type Expect struct {
	Action Action
	Repo   string
	Target string
	Scope  string
}

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)

// NewRequest builds a request issued at now and valid for ttl, with a fresh
// 16-byte nonce. issued_at is now truncated to a UTC whole second, and
// expires_at is issued_at plus ttl truncated to whole seconds. reason is the
// agent's stated reason and may be empty. It returns ErrInvalidRequest when
// ttl is under 1 second or over 15 minutes, or any field breaks a v1 rule.
func NewRequest(action Action, repo, target, scope, reason string, now time.Time, ttl time.Duration) (Request, error) {
	return newRequest(action, repo, target, scope, reason, nil, now, ttl)
}

// NewRequestV2 builds a v2 request as NewRequest builds a v1 one, with
// finding, the caller's own reason for asking, which may be empty. It returns
// ErrInvalidRequest when any field breaks a v2 rule.
func NewRequestV2(action Action, repo, target, scope, reason, finding string, now time.Time, ttl time.Duration) (Request, error) {
	return newRequest(action, repo, target, scope, reason, &finding, now, ttl)
}

// newRequest builds a v1 request when finding is nil, and a v2 one otherwise.
func newRequest(action Action, repo, target, scope, reason string, finding *string, now time.Time, ttl time.Duration) (Request, error) {
	if ttl < time.Second || ttl > maxLifetime {
		return Request{}, fmt.Errorf("%w: lifetime %s is not at least 1s and at most %s", ErrInvalidRequest, ttl, maxLifetime)
	}
	raw := make([]byte, nonceBytes)
	if _, err := rand.Read(raw); err != nil {
		return Request{}, fmt.Errorf("approval: make nonce: %w", err)
	}
	issued := now.UTC().Truncate(time.Second)
	format := Format
	if finding != nil {
		format = FormatV2
	}
	r := Request{
		Action:    action,
		ExpiresAt: issued.Add(ttl.Truncate(time.Second)).Format(timeLayout),
		Finding:   finding,
		Format:    format,
		IssuedAt:  issued.Format(timeLayout),
		Nonce:     base64.RawURLEncoding.EncodeToString(raw),
		Reason:    reason,
		Repo:      repo,
		Scope:     scope,
		Target:    target,
	}
	if err := r.validate(); err != nil {
		return Request{}, err
	}
	return r, nil
}

// Bytes validates r and returns its canonical bytes, the exact bytes nod
// signs after the message prefix.
func (r Request) Bytes() ([]byte, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	return canonical(r)
}

// canonical encodes r with the Go recipe in nod's spec: a JSON encoder with
// HTML escaping off, and no trailing newline.
func canonical(r Request) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// validate applies every field rule of the request's format.
func (r Request) validate() error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidRequest, fmt.Sprintf(format, args...))
	}
	fields := []struct{ name, value string }{
		{"action", string(r.Action)}, {"expires_at", r.ExpiresAt}, {"format", r.Format}, {"issued_at", r.IssuedAt},
		{"nonce", r.Nonce}, {"reason", r.Reason}, {"repo", r.Repo}, {"scope", r.Scope}, {"target", r.Target},
	}
	if r.Finding != nil {
		fields = append(fields, struct{ name, value string }{"finding", *r.Finding})
	}
	for _, f := range fields {
		if !utf8.ValidString(f.value) {
			return bad("%s is not valid UTF-8", f.name)
		}
		for _, c := range f.value {
			if unicode.Is(unicode.Cc, c) || c == '\u2028' || c == '\u2029' {
				return bad("%s holds the character %U", f.name, c)
			}
		}
	}
	switch r.Action {
	case RunCommand, Release, ReadSecret, WriteSecret:
	default:
		return bad("unknown action %q", r.Action)
	}
	switch {
	case r.Format == Format && r.Finding != nil:
		return bad("a %s request has no finding", Format)
	case r.Format == FormatV2 && r.Finding == nil:
		return bad("a %s request needs a finding", FormatV2)
	case r.Format != Format && r.Format != FormatV2:
		return bad("format %q is not %s or %s", r.Format, Format, FormatV2)
	}
	if r.Finding != nil && len(*r.Finding) > maxFinding {
		return bad("finding is over %d bytes", maxFinding)
	}
	issued, err := parseTime(r.IssuedAt)
	if err != nil {
		return bad("issued_at: %v", err)
	}
	expires, err := parseTime(r.ExpiresAt)
	if err != nil {
		return bad("expires_at: %v", err)
	}
	if !expires.After(issued) || expires.Sub(issued) > maxLifetime {
		return bad("expires_at must be after issued_at and at most %s later", maxLifetime)
	}
	if err := checkNonce(r.Nonce); err != nil {
		return err
	}
	if len(r.Reason) > maxReason {
		return bad("reason is over %d bytes", maxReason)
	}
	if !repoPattern.MatchString(r.Repo) {
		return bad("repo %q is not OWNER/NAME", r.Repo)
	}
	if r.Scope == "" {
		return bad("scope is empty")
	}
	if r.Target == "" || len(r.Target) > maxTarget {
		return bad("target is empty or over %d bytes", maxTarget)
	}
	return nil
}

// parseTime reads an RFC 3339 UTC time in whole seconds with a Z suffix.
func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(timeLayout, s)
	if err != nil || t.Format(timeLayout) != s {
		return time.Time{}, fmt.Errorf("%q is not a UTC time in whole seconds, such as 2026-12-02T10:15:00Z", s)
	}
	return t, nil
}

// checkNonce requires canonical unpadded base64url of 16 to 64 bytes.
func checkNonce(nonce string) error {
	_, err := decodeNonce(nonce)
	return err
}

// decodeNonce returns the bytes of a nonce that checkNonce accepts.
func decodeNonce(nonce string) ([]byte, error) {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(nonce)
	if err != nil || len(raw) < minNonce || len(raw) > maxNonce || base64.RawURLEncoding.EncodeToString(raw) != nonce {
		return nil, fmt.Errorf("%w: nonce is not %d to %d bytes of canonical unpadded base64url", ErrInvalidRequest, minNonce, maxNonce)
	}
	return raw, nil
}

// ParsePublicKey reads nod's public key: a PEM SubjectPublicKeyInfo ECDSA
// P-256 key, as `nod key pub` prints it.
func ParsePublicKey(pemBytes []byte) (*ecdsa.PublicKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil || block.Type != "PUBLIC KEY" {
		return nil, errors.New("approval: no PEM PUBLIC KEY block; export the key with nod key pub")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("approval: parse public key: %w", err)
	}
	key, ok := parsed.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("approval: the key is not an ECDSA P-256 public key")
	}
	return key, nil
}

// Check runs nod's checker steps on request, the exact bytes nod signed, and
// signature, its DER ECDSA signature, at time now: the signature against key,
// over the v1 prefix or else the v2 prefix, with the request's format required
// to be the one whose prefix verified; the canonical encoding and every rule
// of that format; issued_at at most a minute ahead
// of now; expiry; an exact match with want; and last, nonces.Use, so only an
// otherwise valid approval uses up its nonce. It returns the parsed request
// when the caller may act.
func Check(key *ecdsa.PublicKey, request, signature []byte, want Expect, now time.Time, nonces NonceStore) (Request, error) {
	if key == nil || nonces == nil {
		return Request{}, errors.New("approval: Check needs a public key and a nonce store")
	}
	signedAs := ""
	for _, f := range []struct{ format, prefix string }{{Format, messagePrefix}, {FormatV2, messagePrefixV2}} {
		digest := sha256.Sum256(append([]byte(f.prefix), request...))
		if ecdsa.VerifyASN1(key, digest[:], signature) {
			signedAs = f.format
			break
		}
	}
	if signedAs == "" {
		return Request{}, ErrBadSignature
	}

	// A signature binds one format. Before v2, a v2 prefix never verified, so
	// a v2 signature on anything but a canonical v2 request stays
	// ErrBadSignature. A v1 signature on a canonical v2 request is
	// ErrBadSignature too. Every other v1 result is unchanged.
	var r Request
	dec := json.NewDecoder(bytes.NewReader(request))
	dec.DisallowUnknownFields()
	decodeErr := dec.Decode(&r)
	var rebuilt []byte
	if decodeErr == nil {
		rebuilt, _ = canonical(r)
	}
	isCanonical := decodeErr == nil && bytes.Equal(rebuilt, request)
	if signedAs == FormatV2 && (!isCanonical || r.Format != FormatV2) ||
		signedAs == Format && isCanonical && r.Format == FormatV2 {
		return Request{}, ErrBadSignature
	}
	if decodeErr != nil {
		return Request{}, fmt.Errorf("%w: %v", ErrInvalidRequest, decodeErr)
	}
	if !isCanonical {
		return Request{}, fmt.Errorf("%w: the bytes are not in canonical form", ErrInvalidRequest)
	}
	if err := r.validate(); err != nil {
		return Request{}, err
	}
	issued, _ := parseTime(r.IssuedAt)
	expires, _ := parseTime(r.ExpiresAt)
	if issued.Sub(now) > maxClockSkew {
		return Request{}, fmt.Errorf("%w: issued_at %s is more than %s ahead of now", ErrInvalidRequest, r.IssuedAt, maxClockSkew)
	}
	if now.After(expires) {
		return Request{}, fmt.Errorf("%w at %s", ErrExpired, r.ExpiresAt)
	}
	for _, f := range []struct{ name, got, want string }{
		{"action", string(r.Action), string(want.Action)},
		{"repo", r.Repo, want.Repo},
		{"target", r.Target, want.Target},
		{"scope", r.Scope, want.Scope},
	} {
		if f.got != f.want {
			return Request{}, fmt.Errorf("%w: %s %q, want %q", ErrMismatch, f.name, f.got, f.want)
		}
	}
	if err := nonces.Use(r.Nonce, expires, now); err != nil {
		return Request{}, err
	}
	return r, nil
}
