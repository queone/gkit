package approve

import (
	"errors"
	"fmt"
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
