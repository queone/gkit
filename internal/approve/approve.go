// Package approve holds the steps that nodgate and latch share to get one
// approval: it finds this Mac's pinned nod public key, nod, and the folder of
// used one-time values, asks nod under a deadline, and checks nod's answer.
// Both utilities read the same files, so a Mac set up for one is set up for
// both. Each caller words its own messages and picks its own exit status.
package approve

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/queone/gkit/approval"
)

// Paths names the files an approval needs. Open fills in each empty one.
type Paths struct {
	Pub    string // pinned nod public key, by default $XDG_CONFIG_HOME/nodgate/nod.pem
	Nonces string // folder of used one-time values, by default $XDG_STATE_HOME/nodgate/nonces
	Nod    string // nod program, by default nod on PATH
}

// Approver asks nod for approvals and checks them.
type Approver struct {
	key    *ecdsa.PublicKey
	nod    string
	nonces approval.NonceDir
}

// NotFoundError reports that no nod program was found.
type NotFoundError struct{ Err error }

func (e *NotFoundError) Error() string { return "find nod: " + e.Err.Error() }
func (e *NotFoundError) Unwrap() error { return e.Err }

// DeniedError reports that nod was asked and the action is not approved: the
// deadline passed, nod wrote no signature, or the approval failed a check.
// Err says which.
type DeniedError struct{ Err error }

func (e *DeniedError) Error() string { return e.Err.Error() }
func (e *DeniedError) Unwrap() error { return e.Err }

// Open finds the files in p and checks each one, so a setup problem shows
// before the person is asked. It creates the nonce folder when absent.
func Open(p Paths) (*Approver, error) {
	if err := p.fill(); err != nil {
		return nil, err
	}
	pemBytes, err := os.ReadFile(p.Pub)
	if err != nil {
		return nil, fmt.Errorf("read this Mac's nod public key: %w; save it there, such as with nod key create > %s", err, p.Pub)
	}
	key, err := approval.ParsePublicKey(pemBytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p.Pub, err)
	}
	nod, err := exec.LookPath(p.Nod)
	if err != nil {
		return nil, &NotFoundError{err}
	}
	a := &Approver{key: key, nod: nod, nonces: approval.NonceDir(p.Nonces)}
	if err := a.nonces.Prepare(); err != nil {
		return nil, err
	}
	return a, nil
}

// Ask has nod ask the person to approve req, stops nod when req expires or
// ctx ends, and checks the answer. It returns nil only for an approval. A
// *DeniedError means that nod was asked and the action is not approved; any
// other error is a setup problem or ctx's own end.
func (a *Approver) Ask(ctx context.Context, req approval.Request) error {
	expires, err := time.Parse(time.RFC3339, req.ExpiresAt)
	if err != nil {
		return fmt.Errorf("request expiry %q: %w", req.ExpiresAt, err)
	}
	ctx, cancel := context.WithDeadline(ctx, expires)
	defer cancel()
	sig, err := approval.Ask(ctx, a.nod, req)
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, approval.ErrNoSignature):
		return &DeniedError{err}
	case err != nil:
		return fmt.Errorf("ask nod: %w", err)
	}
	body, err := req.Bytes()
	if err != nil {
		return err
	}
	want := approval.Expect{Action: req.Action, Repo: req.Repo, Target: req.Target, Scope: req.Scope}
	_, err = approval.Check(a.key, body, sig, want, time.Now(), a.nonces)
	return checked(err)
}

// checked sorts an error from approval.Check: a refused approval is a denial,
// and any other error, such as a nonce that cannot be saved, is not.
func checked(err error) error {
	if err == nil {
		return nil
	}
	for _, refused := range []error{approval.ErrBadSignature, approval.ErrInvalidRequest, approval.ErrExpired, approval.ErrMismatch, approval.ErrReplayed} {
		if errors.Is(err, refused) {
			return &DeniedError{err}
		}
	}
	return fmt.Errorf("check the approval: %w", err)
}

// fill sets each path that the caller left empty.
func (p *Paths) fill() error {
	if p.Nod == "" {
		p.Nod = "nod"
	}
	for _, d := range []struct {
		dst           *string
		env, fallback string
		rel           string
	}{
		{&p.Pub, "XDG_CONFIG_HOME", ".config", "nodgate/nod.pem"},
		{&p.Nonces, "XDG_STATE_HOME", ".local/state", "nodgate/nonces"},
	} {
		if *d.dst != "" {
			continue
		}
		base, err := xdgDir(d.env, d.fallback)
		if err != nil {
			return err
		}
		*d.dst = filepath.Join(base, filepath.FromSlash(d.rel))
	}
	return nil
}

// xdgDir returns the XDG folder in env, or fallback under the home folder
// when env is unset, empty, or not absolute.
func xdgDir(env, fallback string) (string, error) {
	if v := os.Getenv(env); v != "" && filepath.IsAbs(v) {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the home folder for %s: %w", env, err)
	}
	return filepath.Join(home, fallback), nil
}
