package lockbox

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// copyStore copies the store file at src to dst and loads it.
func copyStore(t *testing.T, src, dst string, key []byte) *Store {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := Load(dst, key)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestDivergenceFindsTheSharedSaveAndEachSidesSaves(t *testing.T) {
	dir := t.TempDir()
	st, key := newTestStore(t, dir)
	if _, err := st.AddEntry("~/.a", 0o644, "", UnknownOwnership); err != nil {
		t.Fatal(err)
	}
	shared, err := st.SaveLogged(logged("add ~/.a"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	path := filepath.Join(dir, "vault.store")
	a := copyStore(t, path, filepath.Join(dir, "a.store"), key)
	defer a.Close()
	b := copyStore(t, path, filepath.Join(dir, "b.store"), key)
	defer b.Close()

	rep, err := Divergence(a, b)
	if err != nil || rep.Common.ID != shared.ID || len(rep.OnlyA) != 0 || len(rep.OnlyB) != 0 {
		t.Fatalf("identical copies: %+v %v", rep, err)
	}

	if _, err := a.AddEntry("~/.b", 0o644, "", UnknownOwnership); err != nil {
		t.Fatal(err)
	}
	onA, err := a.SaveLogged(logged("add ~/.b"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddEntry("~/.c", 0o644, "", UnknownOwnership); err != nil {
		t.Fatal(err)
	}
	onB, err := b.SaveLogged(logged("add ~/.c"))
	if err != nil {
		t.Fatal(err)
	}
	beforeA, _ := a.Saves()
	rep, err = Divergence(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Common.ID != shared.ID || len(rep.OnlyA) != 1 || rep.OnlyA[0].ID != onA.ID || len(rep.OnlyB) != 1 || rep.OnlyB[0].ID != onB.ID {
		t.Fatalf("diverged copies: %+v", rep)
	}
	if afterA, _ := a.Saves(); len(afterA) != len(beforeA) {
		t.Fatal("Divergence changed a store")
	}

	other, _ := newTestStore(t, t.TempDir())
	defer other.Close()
	if _, err := other.SaveLogged(logged("init")); err != nil {
		t.Fatal(err)
	}
	if _, err := Divergence(a, other); !errors.Is(err, ErrUnrelated) {
		t.Fatalf("unrelated stores: got %v, want ErrUnrelated", err)
	}
}
