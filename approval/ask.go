package approval

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// ErrNoSignature reports that nod wrote no signature, such as when the
// person declined or nod refused the request.
var ErrNoSignature = errors.New("nod wrote no signature")

// waitDelay bounds how long Ask waits for nod after stopping it.
const waitDelay = time.Second

// Ask has nod at nodPath sign req, by running
// `nod approve <request-file> <signature-file>`, and returns the DER
// signature. nod keeps its own key, which only nod's signed app can use.
// The caller must still run Check on the signature.
//
// ctx must have a deadline, because the Touch ID prompt has none: Ask stops
// nod when ctx ends and then returns ctx.Err() and no signature, even when
// nod wrote one, so a deadline always denies. While ctx is live, Ask returns
// any signature nod wrote, whatever its exit status, since only Check can
// say whether a signature is good. nod's output goes to standard error, so
// the person sees the request it shows. Ask writes the request and the
// signature in a private temporary folder, which it removes before it returns.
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
	runErr := cmd.Run()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sig, err := os.ReadFile(sigPath)
	switch {
	case errors.Is(err, fs.ErrNotExist) || err == nil && len(sig) == 0:
		if runErr != nil {
			return nil, fmt.Errorf("%w: %v", ErrNoSignature, runErr)
		}
		return nil, ErrNoSignature
	case err != nil:
		return nil, fmt.Errorf("approval: read signature: %w", err)
	}
	return sig, nil
}
