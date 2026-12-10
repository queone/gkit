package approval

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// NonceStore records each nonce an accepted approval used, so the same
// approval cannot be used twice.
type NonceStore interface {
	// Use records nonce, valid until expires, and returns ErrReplayed when
	// it was already recorded. now lets the store drop expired records.
	Use(nonce string, expires, now time.Time) error
}

// clock reads the current time for Use's last expiry check; tests replace it.
var clock = time.Now

// NonceDir is a folder that records each used nonce as one file. The caller
// names the folder, such as one under its own state folder. Creating each
// file is atomic, so two processes cannot both accept one approval.
type NonceDir string

// Use records nonce in the folder after Prepare accepts the folder. Each
// record is a file with mode 0600 that holds the expiry. The file is named
// with the nonce's bytes in lowercase hex, so a file system that ignores
// letter case cannot mistake one nonce for another. Use first removes records
// whose expiry is before now. After it creates the record, it returns
// ErrExpired when the current time is past expires: another process removes
// a record only after its expiry, so a removed record cannot let an approval
// be used again, even when the caller paused between Check's expiry check and
// the record.
func (d NonceDir) Use(nonce string, expires, now time.Time) error {
	raw, err := decodeNonce(nonce)
	if err != nil {
		return err
	}
	if err := d.Prepare(); err != nil {
		return err
	}
	d.prune(now)
	path := filepath.Join(string(d), hex.EncodeToString(raw))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return ErrReplayed
	}
	if err != nil {
		return fmt.Errorf("approval: record nonce: %w", err)
	}
	_, werr := f.WriteString(expires.UTC().Format(timeLayout) + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return fmt.Errorf("approval: record nonce: %w", werr)
	}
	if clock().After(expires) {
		return fmt.Errorf("%w while its nonce was recorded", ErrExpired)
	}
	return nil
}

// Prepare creates the folder with mode 0700 when absent. On macOS and Linux
// it refuses the folder, new or existing, when group or other can write it or
// another user owns it, because whoever can delete a record can replay its
// approval. It also refuses a folder its owner cannot write or search, since
// Use could not record a nonce there. Call it before asking for an approval,
// so a bad folder is found before the person approves; Use calls it too.
func (d NonceDir) Prepare() error {
	if err := os.MkdirAll(string(d), 0o700); err != nil {
		return fmt.Errorf("approval: create nonce folder: %w", err)
	}
	info, err := os.Stat(string(d))
	if err != nil {
		return fmt.Errorf("approval: check nonce folder: %w", err)
	}
	return checkPrivate(string(d), info)
}

// prune removes nonce records whose expiry is before now. It leaves any
// other file alone and ignores errors, since a kept record only costs space.
func (d NonceDir) prune(now time.Time) {
	entries, err := os.ReadDir(string(d))
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !isNonceName(e.Name()) {
			continue
		}
		path := filepath.Join(string(d), e.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		expires, err := parseTime(strings.TrimSpace(string(b)))
		if err == nil && expires.Before(now) {
			os.Remove(path)
		}
	}
}

// isNonceName reports whether name is lowercase hex of 16 to 64 bytes.
func isNonceName(name string) bool {
	if len(name) < 2*minNonce || len(name) > 2*maxNonce || len(name)%2 != 0 {
		return false
	}
	for _, c := range name {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
