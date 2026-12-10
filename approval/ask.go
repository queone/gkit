package approval

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// ErrNoSignature reports that nod wrote no signature, such as when the
// person declined or nod refused the request.
var ErrNoSignature = errors.New("nod wrote no signature")

const (
	// waitDelay bounds how long Ask waits for nod after stopping it.
	waitDelay = time.Second
	// maxSignature bounds the signature file; a DER P-256 signature is at
	// most 72 bytes.
	maxSignature = 4 << 10
)

// Ask has nod at nodPath sign req, by running
// `nod approve <request-file> <signature-file>`, and returns the DER
// signature. nod keeps its own key, which only nod's signed app can use.
// The caller must still run Check on the signature.
//
// ctx must have a deadline, because the Touch ID prompt has none: Ask stops
// nod when ctx ends and then returns ctx.Err() and no signature, even when
// nod wrote one, so a deadline always denies. While ctx is live, Ask returns
// any signature nod wrote, whatever its exit status, since only Check can
// say whether a signature is good. A nod that cannot start returns an error
// that is not ErrNoSignature. Ask reads the signature only from a regular file
// of at most 4 KiB. nod writes the request details to the caller's standard
// error, which a caller such as a hook may capture; the system prompt shows
// only the headline. Ask writes the request and the signature in a private
// temporary folder, which it removes before it returns.
func Ask(ctx context.Context, nodPath string, req Request) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("approval: Ask needs a context with a deadline, because the Touch ID prompt has none")
	}
	body, err := req.Bytes()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "approval-")
	if err != nil {
		return nil, fmt.Errorf("approval: create temporary folder: %w", err)
	}
	defer os.RemoveAll(dir)
	reqPath := filepath.Join(dir, "request.json")
	sigPath := filepath.Join(dir, "signature")
	if err := os.WriteFile(reqPath, body, 0o600); err != nil {
		return nil, fmt.Errorf("approval: write request: %w", err)
	}

	cmd := exec.CommandContext(ctx, nodPath, "approve", reqPath, sigPath)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	cmd.WaitDelay = waitDelay
	if err := cmd.Start(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("approval: start nod %s: %w", nodPath, err)
	}
	runErr := cmd.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sig, err := readSignature(sigPath)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	switch {
	case err != nil:
		return nil, err
	case len(sig) == 0:
		if runErr != nil {
			return nil, fmt.Errorf("%w: %v", ErrNoSignature, runErr)
		}
		return nil, ErrNoSignature
	}
	return sig, nil
}

// readSignature returns the signature at path, or nothing when the file is
// absent. It refuses anything but a regular file of at most maxSignature
// bytes, and opens the file without blocking, so a named pipe cannot hold it.
func readSignature(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("approval: read signature: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("approval: signature %s is not a regular file; nod writes a regular file", path)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("approval: read signature: %w", err)
	}
	defer f.Close()
	if info, err = f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("approval: signature %s is not a regular file; nod writes a regular file", path)
	}
	sig, err := io.ReadAll(io.LimitReader(f, maxSignature+1))
	if err != nil {
		return nil, fmt.Errorf("approval: read signature: %w", err)
	}
	if len(sig) > maxSignature {
		return nil, fmt.Errorf("approval: signature %s is larger than %d bytes; a nod signature is at most 72", path, maxSignature)
	}
	return sig, nil
}
