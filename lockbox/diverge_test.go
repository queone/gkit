package lockbox

import (
	"bytes"
	"errors"
	"fmt"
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
	t.Parallel()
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

// split is a store saved with shared entries, then loaded as two copies:
// this, the store, and other, a conflict copy beside it.
type split struct {
	this, other *Store
	key         []byte
	ids         map[string]int64
	shared      SaveRecord
}

// newSplit saves one entry per target with content "<target>-base", then
// loads two copies of the file.
func newSplit(t *testing.T, targets ...string) split {
	t.Helper()
	dir := t.TempDir()
	st, key := newTestStore(t, dir)
	ids := map[string]int64{}
	for _, target := range targets {
		e, err := st.AddEntry(target, 0o644, "", UnknownOwnership)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.AddVersion(e.ID, []byte(target+"-base"), "np10"); err != nil {
			t.Fatal(err)
		}
		ids[target] = e.ID
	}
	shared, err := st.SaveLogged(logged("base"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	path := filepath.Join(dir, "vault.store")
	sp := split{key: key, ids: ids, shared: shared}
	sp.this, err = Load(path, key)
	if err != nil {
		t.Fatal(err)
	}
	sp.other = copyStore(t, path, filepath.Join(dir, "vault (np11).store"), key)
	t.Cleanup(func() { sp.this.Close(); sp.other.Close() })
	return sp
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func save(t *testing.T, st *Store, action string) SaveRecord {
	t.Helper()
	r, err := st.SaveLogged(logged(action))
	must(t, err)
	return r
}

func live(t *testing.T, st *Store, target string) (Entry, bool) {
	t.Helper()
	entries, err := st.Entries()
	must(t, err)
	for _, e := range entries {
		if e.Target == target {
			return e, true
		}
	}
	return Entry{}, false
}

func latest(t *testing.T, st *Store, id int64) string {
	t.Helper()
	v, _, err := st.Latest(id)
	must(t, err)
	return string(v.Content)
}

func TestMergeAppliesChangesMadeOnlyOnTheOtherCopy(t *testing.T) {
	t.Parallel()
	sp := newSplit(t, "~/.a", "~/.b", "~/.c", "~/.d")
	_, err := sp.other.AddVersion(sp.ids["~/.a"], []byte("a-other"), "np11")
	must(t, err)
	must(t, sp.other.SetMode(sp.ids["~/.b"], 0o600))
	must(t, sp.other.SetTarget(sp.ids["~/.c"], "~/.c2"))
	must(t, sp.other.RemoveEntry(sp.ids["~/.d"]))
	save(t, sp.other, "other edits")
	own, err := sp.this.AddEntry("~/.mine", 0o644, "", UnknownOwnership)
	must(t, err)
	save(t, sp.this, "this edit")
	otherFile, _ := os.ReadFile(sp.other.Path)
	want, _, _ := sp.other.Latest(sp.ids["~/.a"])

	res, err := sp.this.Merge(sp.other, nil)
	if err != nil || len(res.Conflicts) != 0 || len(res.Applied) != 4 || len(res.Merged) != 1 {
		t.Fatalf("merge result %+v %v", res, err)
	}
	got, _, _ := sp.this.Latest(sp.ids["~/.a"])
	if string(got.Content) != "a-other" || got.CapturedOn != "np11" || !got.CapturedAt.Equal(want.CapturedAt) || got.SHA256 != want.SHA256 {
		t.Fatalf("copied version %+v, want %+v", got, want)
	}
	if b, _ := live(t, sp.this, "~/.b"); b.Mode != 0o600 {
		t.Fatalf("mode after merge %o", b.Mode)
	}
	if _, ok := live(t, sp.this, "~/.c2"); !ok {
		t.Fatal("rename did not reach the store")
	}
	if _, ok := live(t, sp.this, "~/.d"); ok {
		t.Fatal("removal did not reach the store")
	}
	if e, ok := live(t, sp.this, "~/.mine"); !ok || e.ID != own.ID {
		t.Fatal("the store lost its own change")
	}
	if now, _ := os.ReadFile(sp.other.Path); !bytes.Equal(now, otherFile) {
		t.Fatal("merge changed the other copy's file")
	}
}

func TestMergeGivesTheOtherCopysNewEntriesFreshIDs(t *testing.T) {
	t.Parallel()
	sp := newSplit(t, "~/.a")
	mine, err := sp.this.AddEntry("~/.x", 0o644, "", UnknownOwnership)
	must(t, err)
	_, err = sp.this.AddVersion(mine.ID, []byte("x"), "np10")
	must(t, err)
	save(t, sp.this, "add x")
	theirs, err := sp.other.AddEntry("~/.y", 0o644, "", UnknownOwnership)
	must(t, err)
	_, err = sp.other.AddVersion(theirs.ID, []byte("y"), "np11")
	must(t, err)
	save(t, sp.other, "add y")
	if mine.ID != theirs.ID {
		t.Fatalf("test setup: ids %d and %d should match", mine.ID, theirs.ID)
	}
	if _, err := sp.this.Merge(sp.other, nil); err != nil {
		t.Fatal(err)
	}
	x, okX := live(t, sp.this, "~/.x")
	y, okY := live(t, sp.this, "~/.y")
	if !okX || !okY || x.ID != mine.ID || y.ID == mine.ID || latest(t, sp.this, y.ID) != "y" || latest(t, sp.this, x.ID) != "x" {
		t.Fatalf("entries after merge: x=%+v y=%+v", x, y)
	}
}

func TestMergeReportsAnEntryChangedOnBothCopies(t *testing.T) {
	t.Parallel()
	for _, choice := range []Side{0, KeepThis, KeepOther} {
		sp := newSplit(t, "~/.a", "~/.same")
		a := sp.ids["~/.a"]
		_, err := sp.this.AddVersion(a, []byte("a-this"), "np10")
		must(t, err)
		_, err = sp.this.AddVersion(sp.ids["~/.same"], []byte("same"), "np10")
		must(t, err)
		save(t, sp.this, "this")
		_, err = sp.other.AddVersion(a, []byte("a-other-1"), "np11")
		must(t, err)
		_, err = sp.other.AddVersion(a, []byte("a-other-2"), "np11")
		must(t, err)
		_, err = sp.other.AddVersion(sp.ids["~/.same"], []byte("same"), "np11")
		must(t, err)
		save(t, sp.other, "other")

		var choices map[string]Side
		if choice != 0 {
			choices = map[string]Side{fmt.Sprintf("entry %d", a): choice}
		}
		res, err := sp.this.Merge(sp.other, choices)
		switch choice {
		case 0:
			if !errors.Is(err, ErrConflicts) || len(res.Conflicts) != 1 || res.Conflicts[0].ThisID != a || res.Conflicts[0].OtherID != a {
				t.Fatalf("unresolved: %+v %v", res, err)
			}
			if latest(t, sp.this, a) != "a-this" {
				t.Fatal("an unresolved merge changed the store")
			}
			if err := sp.this.Save(); err != nil {
				t.Fatalf("an unresolved merge left pending changes: %v", err)
			}
		case KeepThis:
			must(t, err)
			if latest(t, sp.this, a) != "a-this" {
				t.Fatalf("KeepThis content %q", latest(t, sp.this, a))
			}
		case KeepOther:
			must(t, err)
			vs, _ := sp.this.Versions(a)
			seen := map[int64]bool{}
			for i, v := range vs {
				if seen[v.Generation] || (i > 0 && v.Generation <= vs[i-1].Generation) {
					t.Fatalf("version generations %+v", vs)
				}
				seen[v.Generation] = true
			}
			if len(vs) != 4 || latest(t, sp.this, a) != "a-other-2" || string(vs[1].Content) != "a-this" {
				t.Fatalf("KeepOther versions %+v", vs)
			}
		}
	}
}

func TestMergeResolvesBothCopiesAddingOneTarget(t *testing.T) {
	t.Parallel()
	for _, choice := range []Side{0, KeepThis, KeepOther} {
		sp := newSplit(t, "~/.a")
		mine, err := sp.this.AddEntry("~/.z", 0o644, "", UnknownOwnership)
		must(t, err)
		save(t, sp.this, "add z here")
		theirs, err := sp.other.AddEntry("~/.z", 0o600, "", UnknownOwnership)
		must(t, err)
		save(t, sp.other, "add z there")
		choices := map[string]Side{"target ~/.z@": choice}
		res, err := sp.this.Merge(sp.other, choices)
		switch choice {
		case 0:
			if !errors.Is(err, ErrConflicts) || len(res.Conflicts) != 1 || res.Conflicts[0].ThisID != mine.ID || res.Conflicts[0].OtherID != theirs.ID {
				t.Fatalf("unresolved: %+v %v", res, err)
			}
		case KeepThis:
			must(t, err)
			z, ok := live(t, sp.this, "~/.z")
			all, _ := sp.this.AllEntries()
			if !ok || z.ID != mine.ID || len(all) != 2 {
				t.Fatalf("KeepThis entries %+v", all)
			}
		case KeepOther:
			must(t, err)
			z, ok := live(t, sp.this, "~/.z")
			if !ok || z.ID == mine.ID || z.Mode != 0o600 {
				t.Fatalf("KeepOther live entry %+v", z)
			}
			all, _ := sp.this.AllEntries()
			for _, e := range all {
				if e.ID == mine.ID && !e.Removed {
					t.Fatal("KeepOther left the store's entry live")
				}
			}
		}
	}
}

func TestMergeResolvesARenameOntoAHeldTarget(t *testing.T) {
	t.Parallel()
	for _, choice := range []Side{0, KeepThis, KeepOther} {
		sp := newSplit(t, "~/.c")
		c := sp.ids["~/.c"]
		mine, err := sp.this.AddEntry("~/.n", 0o644, "", UnknownOwnership)
		must(t, err)
		save(t, sp.this, "add n")
		must(t, sp.other.SetTarget(c, "~/.n"))
		save(t, sp.other, "rename c")
		res, err := sp.this.Merge(sp.other, map[string]Side{"target ~/.n@": choice})
		switch choice {
		case 0:
			if !errors.Is(err, ErrConflicts) || len(res.Conflicts) != 1 || res.Conflicts[0].ThisID != mine.ID || res.Conflicts[0].OtherID != c {
				t.Fatalf("unresolved: %+v %v", res, err)
			}
		case KeepThis:
			must(t, err)
			cc, okC := live(t, sp.this, "~/.c")
			n, okN := live(t, sp.this, "~/.n")
			if !okC || cc.ID != c || !okN || n.ID != mine.ID {
				t.Fatalf("KeepThis: c=%+v n=%+v", cc, n)
			}
		case KeepOther:
			must(t, err)
			n, ok := live(t, sp.this, "~/.n")
			if !ok || n.ID != c {
				t.Fatalf("KeepOther live ~/.n %+v", n)
			}
			if _, ok := live(t, sp.this, "~/.c"); ok {
				t.Fatal("KeepOther left ~/.c live")
			}
		}
	}
}

func TestMergeHandlesEntriesThatTradeTargets(t *testing.T) {
	t.Parallel()
	sp := newSplit(t, "~/.p", "~/.q")
	p, q := sp.ids["~/.p"], sp.ids["~/.q"]
	must(t, sp.other.SetTarget(p, "~/.tmp"))
	must(t, sp.other.SetTarget(q, "~/.p"))
	must(t, sp.other.SetTarget(p, "~/.q"))
	save(t, sp.other, "swap")
	if _, err := sp.this.Merge(sp.other, nil); err != nil {
		t.Fatal(err)
	}
	if e, _ := live(t, sp.this, "~/.p"); e.ID != q {
		t.Fatalf("~/.p holds %+v, want entry %d", e, q)
	}
	if e, _ := live(t, sp.this, "~/.q"); e.ID != p {
		t.Fatalf("~/.q holds %+v, want entry %d", e, p)
	}
}

func TestMergeLetsAPurgeWin(t *testing.T) {
	t.Parallel()
	for _, choice := range []Side{KeepThis, KeepOther} {
		sp := newSplit(t, "~/.a", "~/.b")
		a, b := sp.ids["~/.a"], sp.ids["~/.b"]
		_, err := sp.this.AddVersion(a, []byte("a-this"), "np10")
		must(t, err)
		must(t, sp.this.RemoveEntry(b))
		must(t, sp.this.Purge(b))
		save(t, sp.this, "this")
		must(t, sp.other.RemoveEntry(a))
		must(t, sp.other.Purge(a))
		_, err = sp.other.AddVersion(b, []byte("b-secret-again"), "np11")
		must(t, err)
		save(t, sp.other, "other")
		choices := map[string]Side{fmt.Sprintf("entry %d", a): choice, fmt.Sprintf("entry %d", b): choice}
		if _, err := sp.this.Merge(sp.other, choices); err != nil {
			t.Fatalf("choice %d: %v", choice, err)
		}
		for _, id := range []int64{a, b} {
			vs, _ := sp.this.Versions(id)
			for _, v := range vs {
				if !v.Purged || len(v.Content) != 0 {
					t.Fatalf("choice %d: entry %d version %+v not purged", choice, id, v)
				}
			}
			if _, ok := live(t, sp.this, map[int64]string{a: "~/.a", b: "~/.b"}[id]); ok {
				t.Fatalf("choice %d: purged entry %d is live", choice, id)
			}
		}
		if n, _ := sp.this.VersionCount(b); n != 1 {
			t.Fatalf("choice %d: a purge in the store copied %d versions, want 1 kept", choice, n)
		}
		save(t, sp.this, "merge")
		plain := decryptedImage(t, sp.this.Path, sp.key)
		if bytes.Contains(plain, []byte("a-this")) || bytes.Contains(plain, []byte("b-secret-again")) {
			t.Fatalf("choice %d: purged content survived the merge", choice)
		}
	}
}

func TestMergeIsRecordedAndHappensOnce(t *testing.T) {
	t.Parallel()
	sp := newSplit(t, "~/.a")
	_, err := sp.other.AddVersion(sp.ids["~/.a"], []byte("a2"), "np11")
	must(t, err)
	otherSave := save(t, sp.other, "other")
	res, err := sp.this.Merge(sp.other, nil)
	must(t, err)
	if _, err := sp.this.Merge(sp.other, nil); !errors.Is(err, ErrUnrecorded) {
		t.Fatalf("second merge before saving: got %v, want ErrUnrecorded", err)
	}
	if err := sp.this.Save(); !errors.Is(err, ErrUnrecorded) {
		t.Fatalf("plain save after merge: got %v, want ErrUnrecorded", err)
	}
	r := save(t, sp.this, "merge")
	if got, _ := sp.this.SaveEntries(r.ID); len(got) != 1 || got[0].ID != sp.ids["~/.a"] {
		t.Fatalf("merge save records %+v", got)
	}
	var merge string
	must(t, sp.this.conn.QueryRowContext(bg, "select merge_id from merged_saves where save_id = ?", otherSave.ID).Scan(&merge))
	if merge != r.ID || len(res.Merged) != 1 || res.Merged[0] != otherSave.ID {
		t.Fatalf("merged save %s recorded under %q, result %+v", otherSave.ID, merge, res)
	}
	rep, err := Divergence(sp.this, sp.other)
	if err != nil || len(rep.OnlyB) != 0 {
		t.Fatalf("divergence after merge %+v %v", rep, err)
	}
	if again, err := sp.this.Merge(sp.other, nil); err != nil || len(again.Applied) != 0 {
		t.Fatalf("merging a merged copy again: %+v %v", again, err)
	}
	_, err = sp.other.AddVersion(sp.ids["~/.a"], []byte("a3"), "np11")
	must(t, err)
	save(t, sp.other, "other again")
	if _, err := sp.this.Merge(sp.other, nil); !errors.Is(err, ErrMerged) {
		t.Fatalf("merging a partly merged copy: got %v, want ErrMerged", err)
	}
}

func TestMergeRefusesUnrelatedOrPreHistoryCopies(t *testing.T) {
	t.Parallel()
	sp := newSplit(t, "~/.a")
	other, _ := newTestStore(t, t.TempDir())
	defer other.Close()
	save(t, other, "init")
	if _, err := sp.this.Merge(other, nil); !errors.Is(err, ErrUnrelated) {
		t.Fatalf("unrelated copy: got %v, want ErrUnrelated", err)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "vault.store")
	key := mustKey(t)
	h := newTestHeader(t, key, "pw")
	h.Generation = 5
	writeV2Store(t, path, key, h)
	this, err := Load(path, key)
	must(t, err)
	defer this.Close()
	copyPath := filepath.Join(dir, "copy.store")
	b, _ := os.ReadFile(path)
	must(t, os.WriteFile(copyPath, b, 0o600))
	old, err := Load(copyPath, key)
	must(t, err)
	defer old.Close()
	save(t, old, "baseline on the copy")
	if _, err := this.Merge(old, nil); !errors.Is(err, ErrNoHistory) {
		t.Fatalf("shared save before history: got %v, want ErrNoHistory", err)
	}
}

func TestMergeAddsAnEntryTheOtherCopyAddedAndPurgedAsPurged(t *testing.T) {
	t.Parallel()
	sp := newSplit(t, "~/.a")
	e, err := sp.other.AddEntry("~/.leak", 0o600, "", UnknownOwnership)
	must(t, err)
	_, err = sp.other.AddVersion(e.ID, []byte("leaked-token-77"), "np11")
	must(t, err)
	save(t, sp.other, "add leak")
	must(t, sp.other.RemoveEntry(e.ID))
	must(t, sp.other.Purge(e.ID))
	save(t, sp.other, "purge leak")
	res, err := sp.this.Merge(sp.other, nil)
	must(t, err)
	if len(res.Applied) != 1 || !res.Applied[0].Removed || res.Applied[0].Target != "~/.leak" {
		t.Fatalf("applied %+v", res.Applied)
	}
	vs, _ := sp.this.Versions(res.Applied[0].ID)
	if len(vs) != 1 || !vs[0].Purged || len(vs[0].Content) != 0 {
		t.Fatalf("versions of the purged addition %+v", vs)
	}
	save(t, sp.this, "merge")
	if bytes.Contains(decryptedImage(t, sp.this.Path, sp.key), []byte("leaked-token-77")) {
		t.Fatal("purged content reached the store")
	}
}

func TestMergeRechecksTargetsAfterAKeepThisChoice(t *testing.T) {
	t.Parallel()
	setup := func() (split, int64, int64, int64) {
		sp := newSplit(t, "~/.x", "~/.y")
		x, y := sp.ids["~/.x"], sp.ids["~/.y"]
		n, err := sp.this.AddEntry("~/.n", 0o644, "", UnknownOwnership)
		must(t, err)
		save(t, sp.this, "add n")
		must(t, sp.other.SetTarget(x, "~/.n"))
		must(t, sp.other.SetTarget(y, "~/.x"))
		save(t, sp.other, "move x and y")
		return sp, x, y, n.ID
	}

	sp, x, _, n := setup()
	res, err := sp.this.Merge(sp.other, nil)
	if !errors.Is(err, ErrConflicts) || len(res.Conflicts) != 1 || res.Conflicts[0].Key != "target ~/.n@" || res.Conflicts[0].ThisID != n {
		t.Fatalf("first pass: %+v %v", res.Conflicts, err)
	}

	res, err = sp.this.Merge(sp.other, map[string]Side{"target ~/.n@": KeepThis})
	if !errors.Is(err, ErrConflicts) || len(res.Conflicts) != 1 || res.Conflicts[0].Key != "target ~/.x@" || res.Conflicts[0].ThisID != x {
		t.Fatalf("KeepThis must expose the collision on ~/.x: %+v %v", res.Conflicts, err)
	}
	if e, _ := live(t, sp.this, "~/.x"); e.ID != x {
		t.Fatal("an unresolved merge changed the store")
	}
	if err := sp.this.Save(); err != nil {
		t.Fatalf("an unresolved merge left pending changes: %v", err)
	}

	sp, x, y, n := setup()
	if _, err := sp.this.Merge(sp.other, map[string]Side{"target ~/.n@": KeepThis, "target ~/.x@": KeepThis}); err != nil {
		t.Fatal(err)
	}
	for target, id := range map[string]int64{"~/.x": x, "~/.y": y, "~/.n": n} {
		if e, ok := live(t, sp.this, target); !ok || e.ID != id {
			t.Fatalf("KeepThis on both: %s holds %+v, want entry %d", target, e, id)
		}
	}

	sp, x, y, n = setup()
	if _, err := sp.this.Merge(sp.other, map[string]Side{"target ~/.n@": KeepThis, "target ~/.x@": KeepOther}); err != nil {
		t.Fatal(err)
	}
	if e, ok := live(t, sp.this, "~/.x"); !ok || e.ID != y {
		t.Fatalf("KeepOther on ~/.x: it holds %+v, want entry %d", e, y)
	}
	if e, ok := live(t, sp.this, "~/.n"); !ok || e.ID != n {
		t.Fatalf("KeepThis on ~/.n: it holds %+v, want entry %d", e, n)
	}
	all, _ := sp.this.AllEntries()
	for _, e := range all {
		if e.ID == x && !e.Removed {
			t.Fatal("the blocking entry stayed live after KeepOther")
		}
	}
}

func TestMergeGivesEachTargetAndHostItsOwnConflictKey(t *testing.T) {
	t.Parallel()
	pairs := [][2]string{{"a@b", "c"}, {"a", "b@c"}, {"50%", ""}, {"50%25", ""}}
	sp := newSplit(t, "~/.base")
	for _, st := range []*Store{sp.this, sp.other} {
		for _, p := range pairs {
			_, err := st.AddEntry(p[0], 0o644, p[1], UnknownOwnership)
			must(t, err)
		}
		save(t, st, "add pairs")
	}
	res, err := sp.this.Merge(sp.other, nil)
	if !errors.Is(err, ErrConflicts) || len(res.Conflicts) != len(pairs) {
		t.Fatalf("want %d target conflicts: %+v %v", len(pairs), res.Conflicts, err)
	}
	keys := map[string]string{}
	for _, c := range res.Conflicts {
		if prev, dup := keys[c.Key]; dup {
			t.Fatalf("key %q names both %s and %s@%s", c.Key, prev, c.Target, c.Host)
		}
		keys[c.Key] = c.Target + "@" + c.Host
	}
	for key, want := range map[string]string{
		"target a%40b@c":  "a@b@c",
		"target a@b%40c":  "a@b@c",
		"target 50%25@":   "50%@",
		"target 50%2525@": "50%25@",
	} {
		if _, ok := keys[key]; !ok {
			t.Errorf("no conflict has key %q (for %s); keys %v", key, want, keys)
		}
	}

	choices := map[string]Side{}
	for key := range keys {
		choices[key] = KeepThis
	}
	delete(choices, "target a@b%40c")
	res, err = sp.this.Merge(sp.other, choices)
	if !errors.Is(err, ErrConflicts) || len(res.Conflicts) != 1 || res.Conflicts[0].Target != "a" || res.Conflicts[0].Host != "b@c" {
		t.Fatalf("a choice for one pair settled another: %+v %v", res.Conflicts, err)
	}
}
