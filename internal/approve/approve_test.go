package approve

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/queone/gkit/approval"
)

func TestCheckedSortsEveryRefusalAsADenial(t *testing.T) {
	t.Parallel()
	if err := checked(nil); err != nil {
		t.Fatalf("an accepted approval gives %v", err)
	}
	for _, refused := range []error{
		approval.ErrBadSignature, approval.ErrInvalidRequest, approval.ErrExpired, approval.ErrMismatch, approval.ErrReplayed,
	} {
		var denied *DeniedError
		if err := checked(fmt.Errorf("%w: why", refused)); !errors.As(err, &denied) || err.Error() != refused.Error()+": why" {
			t.Errorf("%v gives %v, want a denial with the same text", refused, err)
		}
	}
	var denied *DeniedError
	if err := checked(errors.New("disk full")); errors.As(err, &denied) || !strings.HasPrefix(err.Error(), "check the approval: ") {
		t.Errorf("a failed record gives %v, want an error that is not a denial", err)
	}
}

// Open reads the pinned key and records used requests under nod/ in the XDG
// folders by default, and a missing key's message names the path and both
// commands that pin it: one for a new key, one for an existing key. It runs
// alone, since it sets the process environment.
//
//gavel:serial t.Setenv sets XDG_CONFIG_HOME and XDG_STATE_HOME for the process
func TestOpenUsesNodFoldersAndNamesHowToPinAMissingKey(t *testing.T) {
	config, state := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("XDG_STATE_HOME", state)
	var p Paths
	if err := p.fill(); err != nil {
		t.Fatal(err)
	}
	pub := filepath.Join(config, "nod", "nod.pem")
	if p.Pub != pub || p.Nonces != filepath.Join(state, "nod", "nonces") {
		t.Errorf("defaults %q and %q, want %q and %q", p.Pub, p.Nonces, pub, filepath.Join(state, "nod", "nonces"))
	}
	_, err := Open(Paths{})
	if err == nil {
		t.Fatal("Open with no pinned key succeeded")
	}
	for _, want := range []string{"nod key create > " + pub, "nod key pub > " + pub} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the missing key's message lacks %q: %v", want, err)
		}
	}
}
