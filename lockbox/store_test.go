package lockbox

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newTestStore(t *testing.T, dir string) (*Store, []byte) {
	t.Helper()
	key := mustKey(t)
	h := newTestHeader(t, key, "pw")
	h.Generation = 0
	st, err := Create(filepath.Join(dir, "vault.store"), h, key)
	if err != nil {
		t.Fatal(err)
	}
	return st, key
}

// logged builds the SaveInfo for a test save on np10.
func logged(action string) SaveInfo {
	return SaveInfo{Host: "np10", User: "tek1", Action: action, At: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
}

func TestStoreLifecycleWritesOnlyTheStoreFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, key := newTestStore(t, dir)
	e, err := st.AddEntry("~/.bashrc", 0o644, "", Ownership{UID: 501, GID: 20, Owner: "tek1", Group: "staff"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddVersion(e.ID, []byte("export X=1\n"), "np10"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveLogged(logged("add ~/.bashrc")); err != nil {
		t.Fatal(err)
	}
	if st.Header.Generation != 1 {
		t.Fatalf("generation after first save %d, want 1", st.Header.Generation)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	names := dirNames(t, dir)
	if len(names) != 1 || names[0] != "vault.store" {
		t.Fatalf("directory holds %v, want only vault.store", names)
	}
	info, err := os.Stat(filepath.Join(dir, "vault.store"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("store mode %o, want 600", info.Mode().Perm())
	}

	re, err := Load(filepath.Join(dir, "vault.store"), key)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	entries, err := re.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Target != "~/.bashrc" || entries[0].Mode != 0o644 || entries[0].Host != "" {
		t.Fatalf("entries after reload: %+v", entries)
	}
	if want := (Ownership{UID: 501, GID: 20, Owner: "tek1", Group: "staff"}); entries[0].Ownership != want {
		t.Fatalf("ownership after reload %+v, want %+v", entries[0].Ownership, want)
	}
	if v, err := re.SchemaVersion(); err != nil || v != 5 {
		t.Fatalf("schema version %d %v", v, err)
	}
	v, ok, err := re.Latest(entries[0].ID)
	if err != nil || !ok {
		t.Fatalf("latest: ok=%v err=%v", ok, err)
	}
	if string(v.Content) != "export X=1\n" || v.CapturedOn != "np10" || v.Generation != 1 || v.CapturedAt.IsZero() {
		t.Fatalf("version after reload: %+v", v)
	}
	if re.Header.Generation != 1 {
		t.Fatalf("reloaded generation %d, want 1", re.Header.Generation)
	}
}

func TestStoreVersionsDuplicatesAndTombstones(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, _ := newTestStore(t, dir)
	defer st.Close()
	e, err := st.AddEntry("$XDG_CONFIG_HOME/git/config", 0o600, "", UnknownOwnership)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddEntry("$XDG_CONFIG_HOME/git/config", 0o600, "", UnknownOwnership); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate unbound entry: got %v, want ErrExists", err)
	}
	if _, err := st.AddEntry("$XDG_CONFIG_HOME/git/config", 0o600, "np10", UnknownOwnership); err != nil {
		t.Fatalf("host-bound entry for the same target must be allowed: %v", err)
	}
	if _, ok, err := st.Latest(e.ID); err != nil || ok {
		t.Fatalf("latest on empty entry: ok=%v err=%v", ok, err)
	}
	v1, err := st.AddVersion(e.ID, []byte("one"), "a")
	if err != nil {
		t.Fatal(err)
	}
	v2, err := st.AddVersion(e.ID, []byte("two"), "a")
	if err != nil {
		t.Fatal(err)
	}
	if v1.Generation != 1 || v2.Generation != 2 || v1.SHA256 == v2.SHA256 {
		t.Fatalf("versions: %+v %+v", v1, v2)
	}
	latest, _, _ := st.Latest(e.ID)
	if !bytes.Equal(latest.Content, []byte("two")) {
		t.Fatalf("latest content %q", latest.Content)
	}
	all, err := st.Versions(e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].Generation != 1 || string(all[0].Content) != "one" || all[1].Generation != 2 || string(all[1].Content) != "two" || all[1].CapturedAt.IsZero() {
		t.Fatalf("versions listing: %+v", all)
	}
	if none, err := st.Versions(9999); err != nil || len(none) != 0 {
		t.Fatalf("versions of a missing entry: %v %v", none, err)
	}
	if err := st.SetMode(e.ID, 0o644); err != nil {
		t.Fatal(err)
	}
	entries, _ := st.Entries()
	if entries[0].Mode != 0o644 {
		t.Fatalf("mode after SetMode %o", entries[0].Mode)
	}
	if entries[0].Known() {
		t.Fatalf("unknown ownership must not read as known: %+v", entries[0].Ownership)
	}
	if err := st.SetOwner(e.ID, Ownership{UID: 1, GID: 2, Owner: "u", Group: "g"}); err != nil {
		t.Fatal(err)
	}
	entries, _ = st.Entries()
	if !entries[0].Known() || entries[0].Owner != "u" || entries[0].Group != "g" {
		t.Fatalf("ownership after SetOwner %+v", entries[0].Ownership)
	}
	if err := st.SetHost(e.ID, "np10"); !errors.Is(err, ErrExists) {
		t.Fatalf("SetHost onto an existing binding: got %v, want ErrExists", err)
	}
	if err := st.SetHost(e.ID, "np11"); err != nil {
		t.Fatal(err)
	}
	entries, _ = st.Entries()
	if entries[0].Host != "np10" || entries[1].Host != "np11" {
		t.Fatalf("hosts after SetHost: %+v", entries)
	}
	if n, _ := st.VersionCount(e.ID); n != 2 {
		t.Fatalf("SetHost lost versions: %d", n)
	}
	if err := st.RemoveEntry(e.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.VersionCount(e.ID); n != 2 {
		t.Fatalf("entry removal dropped versions: %d left, want 2", n)
	}
	if err := st.RemoveEntry(e.ID); err == nil {
		t.Fatal("removing a missing entry must fail")
	}
}

func TestStoreSaveDetectsConcurrentWriter(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, key := newTestStore(t, dir)
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	st.Close()
	path := filepath.Join(dir, "vault.store")
	first, err := Load(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := Load(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if _, err := first.AddEntry("~/.a", 0o644, "", UnknownOwnership); err != nil {
		t.Fatal(err)
	}
	if _, err := first.SaveLogged(logged("add ~/.a")); err != nil {
		t.Fatal(err)
	}
	if _, err := second.AddEntry("~/.b", 0o644, "", UnknownOwnership); err != nil {
		t.Fatal(err)
	}
	if _, err := second.SaveLogged(logged("add ~/.b")); !errors.Is(err, ErrConflict) {
		t.Fatalf("second writer: got %v, want ErrConflict", err)
	}
	if n := saveLogCount(t, second); n != 0 {
		t.Fatalf("a failed logged save left %d log rows in memory, want 0", n)
	}
	if err := second.Save(); !errors.Is(err, ErrUnrecorded) {
		t.Fatalf("a failed logged save must keep its entry changes pending: got %v", err)
	}
	check, err := Load(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	entries, _ := check.Entries()
	if len(entries) != 1 || entries[0].Target != "~/.a" {
		t.Fatalf("store on disk holds %+v, want only ~/.a", entries)
	}
}

func TestLoadRejectsWrongKeyAndForeignFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, _ := newTestStore(t, dir)
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	st.Close()
	path := filepath.Join(dir, "vault.store")
	if _, err := Load(path, mustKey(t)); !errors.Is(err, ErrAuth) {
		t.Fatalf("wrong key: got %v", err)
	}
	other := filepath.Join(dir, "plain.txt")
	os.WriteFile(other, []byte("not a store"), 0o600)
	if _, err := Load(other, mustKey(t)); !errors.Is(err, ErrFormat) {
		t.Fatalf("foreign file: got %v", err)
	}
}

// writeV1Store writes a store file in schema version 1 holding one entry
// and one version, the first schema layout.
func writeV1Store(t *testing.T, path string, key []byte, h Header, version string) {
	t.Helper()
	db, conn, err := openMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer conn.Close()
	for _, stmt := range []string{
		"create table meta(key text primary key, value text not null)",
		"create table entries(id integer primary key, target text not null, mode integer not null, host text not null default '', unique(target, host))",
		"create table versions(id integer primary key, entry_id integer not null references entries(id) on delete cascade, generation integer not null, sha256 text not null, content blob not null, captured_at text not null, captured_on text not null)",
		"insert into meta(key, value) values ('schema_version', '" + version + "'), ('created_at', '2026-09-09T00:00:00Z'), ('key_id', 'x')",
		"insert into entries(target, mode, host) values ('~/.bashrc', 420, '')",
		"insert into versions(entry_id, generation, sha256, content, captured_at, captured_on) values (1, 1, 'd', X'6869', '2026-09-09T00:00:00Z', 'np10')",
	} {
		if _, err := conn.ExecContext(bg, stmt); err != nil {
			t.Fatal(err)
		}
	}
	var plain []byte
	if err := conn.Raw(func(dc any) error {
		var e error
		plain, e = dc.(serializer).Serialize()
		return e
	}); err != nil {
		t.Fatal(err)
	}
	file, err := Seal(h, key, plain)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(path, file, 0); err != nil {
		t.Fatal(err)
	}
}

func TestLoadMigratesVersionOneInMemoryAndSaveWritesVersionThree(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.store")
	key := mustKey(t)
	h := newTestHeader(t, key, "pw")
	h.Generation = 1
	writeV1Store(t, path, key, h, "1")

	st, err := Load(path, key)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := st.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Target != "~/.bashrc" || entries[0].Known() {
		t.Fatalf("migrated entries: %+v", entries)
	}
	if v, _ := st.SchemaVersion(); v != 5 {
		t.Fatalf("in-memory schema version %d, want 5", v)
	}
	if v, ok, err := st.Latest(entries[0].ID); err != nil || !ok || string(v.Content) != "hi" || v.Purged {
		t.Fatalf("version after migration: %+v %v %v", v, ok, err)
	}
	st.Close()

	again, err := Load(path, key)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := again.SchemaVersion(); v != 5 {
		t.Fatal("a read-only load must still migrate in memory")
	}
	if err := again.Save(); !errors.Is(err, ErrUnrecorded) {
		t.Fatalf("plain save of a migrated store: got %v, want ErrUnrecorded", err)
	}
	if _, err := again.SaveLogged(logged("migrate")); err != nil {
		t.Fatal(err)
	}
	again.Close()

	saved, err := Load(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer saved.Close()
	var n int
	if err := saved.conn.QueryRowContext(bg, "select count(*) from pragma_table_info('entries') where name in ('uid', 'gid', 'owner', 'grp', 'removed')").Scan(&n); err != nil || n != 5 {
		t.Fatalf("ownership and removed columns after save: %d %v", n, err)
	}
	entries, _ = saved.Entries()
	if len(entries) != 1 || entries[0].Known() {
		t.Fatalf("entries after saved migration: %+v", entries)
	}

	future := filepath.Join(dir, "future.store")
	writeV1Store(t, future, key, h, "6")
	if _, err := Load(future, key); !errors.Is(err, ErrSchema) {
		t.Fatalf("version 6 store: got %v, want ErrSchema", err)
	}
}

func TestSetTargetRenamesAndRefusesCollision(t *testing.T) {
	t.Parallel()
	st, _ := newTestStore(t, t.TempDir())
	defer st.Close()
	a, err := st.AddEntry("dns/a.yaml", 0o600, "", UnknownOwnership)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddVersion(a.ID, []byte("kind: dnsRecordSet\n"), "np10"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddEntry("dns/b.yaml", 0o600, "", UnknownOwnership); err != nil {
		t.Fatal(err)
	}
	if err := st.SetTarget(a.ID, "dns/b.yaml"); !errors.Is(err, ErrExists) {
		t.Fatalf("rename onto a held target: got %v, want ErrExists", err)
	}
	if err := st.SetTarget(a.ID, "zones/a.yaml"); err != nil {
		t.Fatal(err)
	}
	entries, err := st.Entries()
	if err != nil {
		t.Fatal(err)
	}
	targets := []string{}
	for _, e := range entries {
		targets = append(targets, e.Target)
	}
	if len(targets) != 2 || targets[0] != "dns/b.yaml" || targets[1] != "zones/a.yaml" {
		t.Fatalf("targets after rename %v", targets)
	}
	if n, err := st.VersionCount(a.ID); err != nil || n != 1 {
		t.Fatalf("versions after rename %d %v, want 1", n, err)
	}
	if err := st.SetTarget(999, "x.yaml"); err == nil {
		t.Fatal("renaming a missing entry succeeded")
	}
}

// saveLogCount counts the rows in a store's save log.
func saveLogCount(t *testing.T, st *Store) int {
	t.Helper()
	var n int
	if err := st.conn.QueryRowContext(bg, "select count(*) from saves").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSaveLoggedKeepsEveryRowAndLooksThemUp(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, key := newTestStore(t, dir)
	defer st.Close()
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	if n := saveLogCount(t, st); n != 0 {
		t.Fatalf("an unlogged save wrote %d log rows", n)
	}
	at := time.Date(2026, 9, 23, 17, 32, 37, 0, time.UTC)
	seen := map[string]bool{}
	var recs []SaveRecord
	for i := range 150 {
		r, err := st.SaveLogged(SaveInfo{Host: "np10", User: "tek1", Action: fmt.Sprintf("push ~/.f%d", i), Message: "why", At: at})
		if err != nil {
			t.Fatal(err)
		}
		if seen[r.ID] || len(r.ID) != 32 {
			t.Fatalf("save id %q repeated or not 32 hex digits", r.ID)
		}
		seen[r.ID] = true
		if r.Generation != st.Header.Generation || r.Host != "np10" || r.User != "tek1" || r.Message != "why" || !r.At.Equal(at) {
			t.Fatalf("record %+v after saving generation %d", r, st.Header.Generation)
		}
		recs = append(recs, r)
	}

	re, err := Load(filepath.Join(dir, "vault.store"), key)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	all, err := re.Saves()
	if err != nil || len(all) != 150 {
		t.Fatalf("Saves returned %d rows (%v), want 150", len(all), err)
	}
	if all[0].ID != recs[149].ID || all[149].ID != recs[0].ID {
		t.Fatal("Saves must list newest first")
	}
	found, oldest, err := re.LookupSave(recs[0].ID)
	if err != nil || !found || oldest != recs[0].Generation {
		t.Fatalf("first save: found=%v oldest=%d err=%v", found, oldest, err)
	}
	if found, oldest, err := re.LookupSave("nope"); err != nil || found || oldest == 0 {
		t.Fatalf("unknown id: found=%v oldest=%d err=%v", found, oldest, err)
	}
}

func TestUnloggedSaveKeepsTheSaveLog(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.store")
	st, key := newTestStore(t, dir)
	first, err := st.SaveLogged(SaveInfo{Host: "np10", Action: "init", At: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.SaveLogged(SaveInfo{Host: "np11", Action: "add ~/.bashrc", At: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	older, err := Load(path, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := older.Save(); err != nil {
		t.Fatal(err)
	}
	older.Close()

	re, err := Load(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	if n := saveLogCount(t, re); n != 2 {
		t.Fatalf("log holds %d rows after an unlogged save, want 2", n)
	}
	for _, r := range []SaveRecord{first, second} {
		found, oldest, err := re.LookupSave(r.ID)
		if err != nil || !found || oldest != first.Generation {
			t.Fatalf("%s: found=%v oldest=%d err=%v", r.Action, found, oldest, err)
		}
	}
}

func TestLookupSaveOnAnEmptyLog(t *testing.T) {
	t.Parallel()
	st, _ := newTestStore(t, t.TempDir())
	defer st.Close()
	found, oldest, err := st.LookupSave("abc")
	if err != nil || found || oldest != 0 {
		t.Fatalf("empty log: found=%v oldest=%d err=%v", found, oldest, err)
	}
}

func TestWriterVersionRoundTripsWithoutSchemaChange(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, key := newTestStore(t, dir)
	if v, err := st.WriterVersion(); err != nil || v != "" {
		t.Fatalf("new store writer version %q %v, want empty", v, err)
	}
	for _, bad := range []string{"", "v1.11.0\nv1.12.0", "v1.11.0\r"} {
		if err := st.SetWriterVersion(bad); err == nil {
			t.Fatalf("SetWriterVersion(%q) accepted, want an error", bad)
		}
	}
	if err := st.SetWriterVersion("v1.10.0"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetWriterVersion("v1.11.0"); err != nil {
		t.Fatal(err)
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	st.Close()

	re, err := Load(filepath.Join(dir, "vault.store"), key)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	if v, err := re.WriterVersion(); err != nil || v != "v1.11.0" {
		t.Fatalf("writer version after reload %q %v, want v1.11.0", v, err)
	}
	if v, err := re.SchemaVersion(); err != nil || v != 5 {
		t.Fatalf("schema version %d %v, want 5", v, err)
	}
}

// writeV2Store writes a store file in schema version 2 holding two entries,
// one version each, and two logged saves.
func writeV2Store(t *testing.T, path string, key []byte, h Header) {
	t.Helper()
	db, conn, err := openMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer conn.Close()
	for _, stmt := range []string{
		"create table meta(key text primary key, value text not null)",
		"create table entries(id integer primary key, target text not null, mode integer not null, host text not null default '', uid integer, gid integer, owner text, grp text, unique(target, host))",
		"create table versions(id integer primary key, entry_id integer not null references entries(id) on delete cascade, generation integer not null, sha256 text not null, content blob not null, captured_at text not null, captured_on text not null)",
		"create index versions_by_entry on versions(entry_id, generation)",
		"create table saves(id text primary key, generation integer not null, host text not null, at text not null, action text not null)",
		"insert into meta(key, value) values ('schema_version', '2'), ('created_at', '2026-09-09T00:00:00Z'), ('key_id', 'x')",
		"insert into entries(target, mode, host, uid, gid, owner, grp) values ('~/.bashrc', 420, '', 501, 20, 'tek1', 'staff'), ('~/.profile', 384, 'np10', null, null, null, null)",
		"insert into versions(entry_id, generation, sha256, content, captured_at, captured_on) values (1, 1, 'd1', X'6869', '2026-09-09T00:00:00Z', 'np10'), (2, 1, 'd2', X'7878', '2026-09-09T00:00:00Z', 'np10')",
		"insert into saves(id, generation, host, at, action) values ('aaa', 4, 'np10', '2026-09-09T00:00:00Z', 'add ~/.bashrc'), ('bbb', 5, 'np11', '2026-09-10T00:00:00Z', 'add ~/.profile')",
	} {
		if _, err := conn.ExecContext(bg, stmt); err != nil {
			t.Fatal(err)
		}
	}
	var plain []byte
	if err := conn.Raw(func(dc any) error {
		var e error
		plain, e = dc.(serializer).Serialize()
		return e
	}); err != nil {
		t.Fatal(err)
	}
	file, err := Seal(h, key, plain)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(path, file, 0); err != nil {
		t.Fatal(err)
	}
}

func TestLoadMigratesVersionTwoAndRecordsABaseline(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.store")
	key := mustKey(t)
	h := newTestHeader(t, key, "pw")
	h.Generation = 5
	writeV2Store(t, path, key, h)

	st, err := Load(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	entries, err := st.Entries()
	if err != nil || len(entries) != 2 {
		t.Fatalf("migrated entries %+v %v", entries, err)
	}
	if entries[0].Owner != "tek1" || entries[0].Removed || entries[1].Host != "np10" {
		t.Fatalf("migrated entry fields %+v", entries)
	}
	for _, e := range entries {
		if n, _ := st.VersionCount(e.ID); n != 1 {
			t.Fatalf("entry %s has %d versions after migration, want 1", e.Target, n)
		}
		if v, ok, _ := st.Latest(e.ID); !ok || v.Purged || len(v.Content) == 0 {
			t.Fatalf("entry %s version after migration %+v", e.Target, v)
		}
	}
	saves, err := st.Saves()
	if err != nil || len(saves) != 2 || saves[0].ID != "bbb" || saves[0].Parent != "aaa" || saves[1].Parent != "" {
		t.Fatalf("migrated saves %+v %v", saves, err)
	}
	if _, err := st.EntriesAt("bbb"); !errors.Is(err, ErrNoHistory) {
		t.Fatalf("EntriesAt before the baseline: got %v, want ErrNoHistory", err)
	}
	if err := st.Restore(entries[0].ID, "bbb"); !errors.Is(err, ErrNoHistory) {
		t.Fatalf("Restore before the baseline: got %v, want ErrNoHistory", err)
	}
	if _, err := st.AddEntry("~/.bashrc", 0o644, "", UnknownOwnership); !errors.Is(err, ErrExists) {
		t.Fatalf("live duplicate after migration: got %v, want ErrExists", err)
	}
	if err := st.RemoveEntry(entries[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddEntry("~/.bashrc", 0o644, "", UnknownOwnership); err != nil {
		t.Fatalf("re-adding a removed target after migration: %v", err)
	}
	base, err := st.SaveLogged(logged("migrate"))
	if err != nil {
		t.Fatal(err)
	}
	if base.Parent != "bbb" {
		t.Fatalf("baseline parent %q, want bbb", base.Parent)
	}
	recorded, err := st.SaveEntries(base.ID)
	if err != nil || len(recorded) != 3 {
		t.Fatalf("baseline records %d entries (%v), want 3", len(recorded), err)
	}
	if v, _ := st.SchemaVersion(); v != 5 {
		t.Fatalf("schema version %d, want 5", v)
	}
	re, err := Load(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	if v, _ := re.SchemaVersion(); v != 5 {
		t.Fatalf("saved schema version %d, want 5", v)
	}
	if err := re.Save(); err != nil {
		t.Fatalf("plain save of a version 3 store with no changes: %v", err)
	}
}

func TestSaveLoggedRecordsParentAndTouchedEntriesOnly(t *testing.T) {
	t.Parallel()
	st, _ := newTestStore(t, t.TempDir())
	defer st.Close()
	var ids []int64
	for _, target := range []string{"~/.a", "~/.b", "~/.c", "~/.d"} {
		e, err := st.AddEntry(target, 0o644, "", UnknownOwnership)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.AddVersion(e.ID, []byte(target), "np10"); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, e.ID)
	}
	first, err := st.SaveLogged(logged("add four"))
	if err != nil {
		t.Fatal(err)
	}
	if first.Parent != "" {
		t.Fatalf("first save parent %q, want empty", first.Parent)
	}
	if got, _ := st.SaveEntries(first.ID); len(got) != 4 {
		t.Fatalf("first save records %d entries, want 4", len(got))
	}
	if _, err := st.AddVersion(ids[0], []byte("new a"), "np10"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetMode(ids[1], 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.SetHost(ids[2], "np11"); err != nil {
		t.Fatal(err)
	}
	info := SaveInfo{Host: "np11", User: "tek1", Action: "push", Message: "guard files for the release runner", At: time.Now()}
	second, err := st.SaveLogged(info)
	if err != nil {
		t.Fatal(err)
	}
	if second.Parent != first.ID || second.Host != "np11" || second.User != "tek1" || second.Action != "push" || second.Message != info.Message {
		t.Fatalf("second record %+v", second)
	}
	got, err := st.SaveEntries(second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Target != "~/.a" || got[1].Mode != 0o600 || got[2].Host != "np11" {
		t.Fatalf("second save records %+v, want ~/.a, ~/.b, ~/.c only", got)
	}
	for _, s := range got {
		if s.ID == ids[3] {
			t.Fatal("an untouched entry was recorded")
		}
		if s.VersionID == 0 || s.SaveID != second.ID {
			t.Fatalf("recorded state %+v", s)
		}
	}
	if err := st.Save(); err != nil {
		t.Fatalf("plain save with no pending changes: %v", err)
	}
	if err := st.SetMode(ids[3], 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.Save(); !errors.Is(err, ErrUnrecorded) {
		t.Fatalf("plain save with a pending change: got %v, want ErrUnrecorded", err)
	}
}

func TestRemovedEntryKeepsItsHistory(t *testing.T) {
	t.Parallel()
	st, _ := newTestStore(t, t.TempDir())
	defer st.Close()
	e, err := st.AddEntry("~/.zshrc", 0o644, "", UnknownOwnership)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddVersion(e.ID, []byte("one"), "np10"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveLogged(logged("add")); err != nil {
		t.Fatal(err)
	}
	if err := st.RemoveEntry(e.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.RemoveEntry(e.ID); err == nil {
		t.Fatal("removing a removed entry must fail")
	}
	if _, err := st.SaveLogged(logged("rm")); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.VersionCount(e.ID); n != 1 {
		t.Fatalf("removed entry holds %d versions, want 1", n)
	}
	if live, _ := st.Entries(); len(live) != 0 {
		t.Fatalf("Entries lists a removed entry: %+v", live)
	}
	all, err := st.AllEntries()
	if err != nil || len(all) != 1 || !all[0].Removed {
		t.Fatalf("AllEntries %+v %v, want one removed entry", all, err)
	}
	again, err := st.AddEntry("~/.zshrc", 0o644, "", UnknownOwnership)
	if err != nil {
		t.Fatalf("adding a removed target: %v", err)
	}
	if again.ID == e.ID {
		t.Fatal("re-adding a removed target must create a new entry")
	}
}

func TestEntryHistoryAndEntriesAtFollowEachSave(t *testing.T) {
	t.Parallel()
	st, _ := newTestStore(t, t.TempDir())
	defer st.Close()
	e, err := st.AddEntry("dns/a.yaml", 0o644, "", UnknownOwnership)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddVersion(e.ID, []byte("v1"), "np10"); err != nil {
		t.Fatal(err)
	}
	s1, _ := st.SaveLogged(logged("add"))
	steps := []func() error{
		func() error { _, err := st.AddVersion(e.ID, []byte("v2"), "np10"); return err },
		func() error { return st.SetMode(e.ID, 0o600) },
		func() error { return st.SetHost(e.ID, "np11") },
		func() error { return st.SetOwner(e.ID, Ownership{UID: 1, GID: 2, Owner: "u", Group: "g"}) },
		func() error { return st.SetTarget(e.ID, "zones/a.yaml") },
		func() error { return st.RemoveEntry(e.ID) },
	}
	for i, step := range steps {
		if err := step(); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SaveLogged(logged(fmt.Sprintf("step %d", i))); err != nil {
			t.Fatal(err)
		}
	}
	later, err := st.AddEntry("dns/b.yaml", 0o644, "", UnknownOwnership)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveLogged(logged("add b")); err != nil {
		t.Fatal(err)
	}
	hist, err := st.EntryHistory(e.ID)
	if err != nil || len(hist) != 7 {
		t.Fatalf("history holds %d states (%v), want 7", len(hist), err)
	}
	if hist[0].SaveID != s1.ID || hist[1].VersionID == hist[0].VersionID || hist[2].Mode != 0o600 ||
		hist[3].Host != "np11" || hist[4].Owner != "u" || hist[5].Target != "zones/a.yaml" || !hist[6].Removed {
		t.Fatalf("history %+v", hist)
	}
	for i := 1; i < len(hist); i++ {
		if hist[i].Generation <= hist[i-1].Generation {
			t.Fatal("history must run oldest first")
		}
	}
	at, err := st.EntriesAt(hist[2].SaveID)
	if err != nil || len(at) != 1 || at[0].Mode != 0o600 || at[0].Host != "" || at[0].ID == later.ID {
		t.Fatalf("EntriesAt mode save: %+v %v", at, err)
	}
	if _, err := st.EntriesAt("missing"); err == nil {
		t.Fatal("EntriesAt on an unknown save must fail")
	}
}

func TestRestoreReturnsAnEntryToARecordedSave(t *testing.T) {
	t.Parallel()
	st, _ := newTestStore(t, t.TempDir())
	defer st.Close()
	e, err := st.AddEntry("~/.gitconfig", 0o644, "", UnknownOwnership)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddVersion(e.ID, []byte("old"), "np10"); err != nil {
		t.Fatal(err)
	}
	good, _ := st.SaveLogged(logged("add"))
	if _, err := st.AddVersion(e.ID, []byte("new"), "np11"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetMode(e.ID, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.SetTarget(e.ID, "~/.gitconfig.bak"); err != nil {
		t.Fatal(err)
	}
	if err := st.RemoveEntry(e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveLogged(logged("break")); err != nil {
		t.Fatal(err)
	}

	if err := st.Restore(e.ID, good.ID); err != nil {
		t.Fatal(err)
	}
	live, _ := st.Entries()
	if len(live) != 1 || live[0].ID != e.ID || live[0].Target != "~/.gitconfig" || live[0].Mode != 0o644 {
		t.Fatalf("restored entry %+v", live)
	}
	v, _, _ := st.Latest(e.ID)
	if string(v.Content) != "old" || v.Generation != 3 || v.CapturedOn != "np10" {
		t.Fatalf("restored content %+v, want a third version holding old", v)
	}
	if err := st.Save(); !errors.Is(err, ErrUnrecorded) {
		t.Fatalf("a restore must wait for a logged save: got %v", err)
	}
	r, err := st.SaveLogged(logged("restore"))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := st.SaveEntries(r.ID); len(got) != 1 || got[0].Removed || got[0].Target != "~/.gitconfig" {
		t.Fatalf("restore save records %+v", got)
	}
	if err := st.Restore(e.ID, good.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.VersionCount(e.ID); n != 3 {
		t.Fatalf("restoring unchanged content added a version: %d", n)
	}

	if err := st.RemoveEntry(e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddEntry("~/.gitconfig", 0o644, "", UnknownOwnership); err != nil {
		t.Fatal(err)
	}
	if err := st.Restore(e.ID, good.ID); !errors.Is(err, ErrExists) {
		t.Fatalf("restore onto a live target: got %v, want ErrExists", err)
	}
	all, _ := st.AllEntries()
	for _, x := range all {
		if x.ID == e.ID && !x.Removed {
			t.Fatal("a refused restore changed the entry")
		}
	}
}

func TestRestoreRefusesToDropContentAddedAfterTheSave(t *testing.T) {
	t.Parallel()
	st, _ := newTestStore(t, t.TempDir())
	defer st.Close()
	e, err := st.AddEntry("~/.empty", 0o644, "", UnknownOwnership)
	if err != nil {
		t.Fatal(err)
	}
	bare, err := st.SaveLogged(logged("add without content"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddVersion(e.ID, []byte("later"), "np10"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetMode(e.ID, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveLogged(logged("add content")); err != nil {
		t.Fatal(err)
	}
	if err := st.Restore(e.ID, bare.ID); !errors.Is(err, ErrNoContent) {
		t.Fatalf("restore to a content-free save: got %v, want ErrNoContent", err)
	}
	if err := st.Save(); err != nil {
		t.Fatalf("a refused restore left pending changes: %v", err)
	}
	live, _ := st.Entries()
	v, _, _ := st.Latest(e.ID)
	if len(live) != 1 || live[0].Mode != 0o600 || string(v.Content) != "later" {
		t.Fatalf("a refused restore changed the entry: %+v %q", live, v.Content)
	}

	other, err := st.AddEntry("~/.other", 0o644, "", UnknownOwnership)
	if err != nil {
		t.Fatal(err)
	}
	first, err := st.SaveLogged(logged("add other"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetMode(other.ID, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveLogged(logged("chmod other")); err != nil {
		t.Fatal(err)
	}
	if err := st.Restore(other.ID, first.ID); err != nil {
		t.Fatalf("restore with no content on either side: %v", err)
	}
	if live, _ := st.Entries(); live[1].Mode != 0o644 {
		t.Fatalf("restored mode %o, want 644", live[1].Mode)
	}
}

func TestPurgeErasesARemovedEntrysContentAndKeepsItsHistory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, key := newTestStore(t, dir)
	defer st.Close()
	path := filepath.Join(dir, "vault.store")
	e, err := st.AddEntry("~/.aws/credentials", 0o600, "", UnknownOwnership)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddVersion(e.ID, []byte("SECRET-ONE-4f1c"), "np10"); err != nil {
		t.Fatal(err)
	}
	first, err := st.SaveLogged(logged("add"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddVersion(e.ID, []byte("SECRET-TWO-9a2e"), "np10"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveLogged(logged("push")); err != nil {
		t.Fatal(err)
	}
	if err := st.Purge(e.ID); err == nil {
		t.Fatal("purging a live entry must fail")
	}
	if vs, _ := st.Versions(e.ID); len(vs) != 2 || vs[0].Purged || string(vs[0].Content) != "SECRET-ONE-4f1c" {
		t.Fatalf("a refused purge changed versions: %+v", vs)
	}
	if err := st.RemoveEntry(e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveLogged(logged("rm")); err != nil {
		t.Fatal(err)
	}
	if plain := decryptedImage(t, path, key); !bytes.Contains(plain, []byte("SECRET-ONE-4f1c")) {
		t.Fatal("the image check cannot see stored content")
	}
	before, err := st.EntryHistory(e.ID)
	if err != nil {
		t.Fatal(err)
	}

	if err := st.Purge(e.ID); err != nil {
		t.Fatal(err)
	}
	vs, err := st.Versions(e.ID)
	if err != nil || len(vs) != 2 {
		t.Fatalf("versions after purge %+v %v", vs, err)
	}
	for _, v := range vs {
		if !v.Purged || len(v.Content) != 0 || v.SHA256 != "" {
			t.Fatalf("version after purge %+v", v)
		}
	}
	if err := st.Save(); !errors.Is(err, ErrUnrecorded) {
		t.Fatalf("plain save after purge: got %v, want ErrUnrecorded", err)
	}
	r, err := st.SaveLogged(logged("purge"))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := st.SaveEntries(r.ID); len(got) != 1 || got[0].ID != e.ID || !got[0].Removed {
		t.Fatalf("purge save records %+v", got)
	}
	after, err := st.EntryHistory(e.ID)
	if err != nil || len(after) != len(before)+1 {
		t.Fatalf("history after purge has %d states (%v), want %d", len(after), err, len(before)+1)
	}
	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("purge changed recorded state %d: %+v, want %+v", i, after[i], before[i])
		}
	}
	plain := decryptedImage(t, path, key)
	for _, secret := range []string{"SECRET-ONE-4f1c", "SECRET-TWO-9a2e"} {
		if bytes.Contains(plain, []byte(secret)) {
			t.Fatalf("saved image still holds %s", secret)
		}
	}

	if err := st.Restore(e.ID, first.ID); !errors.Is(err, ErrPurged) {
		t.Fatalf("restore to purged content: got %v, want ErrPurged", err)
	}
	if err := st.Save(); err != nil {
		t.Fatalf("a refused restore left pending changes: %v", err)
	}
	all, _ := st.AllEntries()
	if len(all) != 1 || !all[0].Removed {
		t.Fatalf("a refused restore changed the entry: %+v", all)
	}
	if n, _ := st.VersionCount(e.ID); n != 2 {
		t.Fatalf("a refused restore added a version: %d", n)
	}
	if err := st.Purge(9999); err == nil {
		t.Fatal("purging a missing entry must fail")
	}
}

// decryptedImage reads the store file at path and returns its decrypted
// database image.
func decryptedImage(t *testing.T, path string, key []byte) []byte {
	t.Helper()
	file, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, plain, err := Open(file, key)
	if err != nil {
		t.Fatal(err)
	}
	return plain
}

func TestLoadMigratesVersionThreeToFive(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.store")
	st, key := newTestStore(t, dir)
	e, err := st.AddEntry("~/.zshrc", 0o644, "", UnknownOwnership)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddVersion(e.ID, []byte("hi"), "np10"); err != nil {
		t.Fatal(err)
	}
	saved, err := st.SaveLogged(logged("add"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.exec("alter table versions drop column purged", "update meta set value = '3' where key = 'schema_version'"); err != nil {
		t.Fatal(err)
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	st.Close()

	re, err := Load(path, key)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := re.SchemaVersion(); v != 5 {
		t.Fatalf("in-memory schema version %d, want 5", v)
	}
	v, ok, err := re.Latest(e.ID)
	if err != nil || !ok || v.Purged || string(v.Content) != "hi" {
		t.Fatalf("version after migration %+v %v %v", v, ok, err)
	}
	if at, err := re.EntriesAt(saved.ID); err != nil || len(at) != 1 {
		t.Fatalf("history after migration %+v %v", at, err)
	}
	if err := re.Save(); err != nil {
		t.Fatalf("plain save after a version 3 migration: %v", err)
	}
	re.Close()
	again, err := Load(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	var n int
	if err := again.conn.QueryRowContext(bg, "select count(*) from pragma_table_info('versions') where name = 'purged'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("purged column after save: %d %v", n, err)
	}
	if v, _ := again.SchemaVersion(); v != 5 {
		t.Fatalf("saved schema version %d, want 5", v)
	}
}

func TestLoadMigratesVersionFourToFive(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.store")
	st, key := newTestStore(t, dir)
	e, err := st.AddEntry("~/.vimrc", 0o644, "", UnknownOwnership)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddVersion(e.ID, []byte("set nu"), "np10"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveLogged(logged("add")); err != nil {
		t.Fatal(err)
	}
	if err := st.exec("drop table merged_saves", "update meta set value = '4' where key = 'schema_version'"); err != nil {
		t.Fatal(err)
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	st.Close()

	re, err := Load(path, key)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := re.SchemaVersion(); v != 5 {
		t.Fatalf("in-memory schema version %d, want 5", v)
	}
	if v, ok, _ := re.Latest(e.ID); !ok || string(v.Content) != "set nu" {
		t.Fatalf("version after migration %+v", v)
	}
	if err := re.Save(); err != nil {
		t.Fatal(err)
	}
	re.Close()
	again, err := Load(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	var n int
	if err := again.conn.QueryRowContext(bg, "select count(*) from sqlite_master where name = 'merged_saves'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("merged_saves after save: %d %v", n, err)
	}
	if v, _ := again.SchemaVersion(); v != 5 {
		t.Fatalf("saved schema version %d, want 5", v)
	}
}
