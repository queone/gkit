package lockbox

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the pure-Go "sqlite" driver
)

const schemaVersion = 5

const schemaSQL = `
create table if not exists meta(
	key text primary key,
	value text not null
);
create table if not exists entries(
	id integer primary key,
	target text not null,
	mode integer not null,
	host text not null default '',
	uid integer,
	gid integer,
	owner text,
	grp text,
	removed integer not null default 0
);
create unique index if not exists entries_live on entries(target, host) where removed = 0;
create table if not exists versions(
	id integer primary key,
	entry_id integer not null references entries(id) on delete cascade,
	generation integer not null,
	sha256 text not null,
	content blob not null,
	captured_at text not null,
	captured_on text not null,
	purged integer not null default 0
);
create index if not exists versions_by_entry on versions(entry_id, generation);
create table if not exists saves(
	id text primary key,
	generation integer not null,
	host text not null,
	at text not null,
	action text not null,
	parent text not null default '',
	user text not null default '',
	message text not null default ''
);
create table if not exists save_entries(
	save_id text not null references saves(id) on delete cascade,
	entry_id integer not null references entries(id) on delete cascade,
	target text not null,
	mode integer not null,
	host text not null,
	uid integer,
	gid integer,
	owner text,
	grp text,
	removed integer not null,
	version_id integer,
	primary key(save_id, entry_id)
);
create index if not exists save_entries_by_entry on save_entries(entry_id);
create table if not exists merged_saves(
	save_id text primary key,
	merge_id text not null references saves(id) on delete cascade
);
`

// ErrExists reports a target already registered for the same host.
var ErrExists = errors.New("target already registered for this host")

// ErrSchema reports a store whose schema this build does not understand.
var ErrSchema = errors.New("unsupported store schema")

// ErrUnrecorded reports a plain Save while entry changes still wait for a
// logged save to record them.
var ErrUnrecorded = errors.New("entry changes are not recorded; save them with SaveLogged")

// ErrNoHistory reports a save older than the first save that recorded every
// entry's state, so the entry states at that save are unknown.
var ErrNoHistory = errors.New("save predates the recorded change history")

// ErrNoContent reports a restore to a save where the entry held no content
// while it holds content now; a store cannot take content back out.
var ErrNoContent = errors.New("entry held no content at that save")

// ErrPurged reports a restore to a version whose content Purge erased.
var ErrPurged = errors.New("version content was purged")

type serializer interface {
	Serialize() ([]byte, error)
	Deserialize([]byte) error
}

var bg = context.Background()

// Store is an open, in-memory copy of a sealed store file. Every read and
// write goes through one dedicated connection, because loading the database
// image detaches every other pooled connection. The store remembers which
// entries changed since the last logged save, so that save records them.
type Store struct {
	Path    string
	Header  Header
	key     []byte
	db      *sql.DB
	conn    *sql.Conn
	touched map[int64]bool
	vacuum  bool
	merged  []string
}

// Version is one captured copy of an entry's content. A purged version has
// empty Content and SHA256.
type Version struct {
	ID         int64
	Generation int64
	SHA256     string
	Content    []byte
	CapturedAt time.Time
	CapturedOn string
	Purged     bool
}

func openMemory() (*sql.DB, *sql.Conn, error) {
	db, err := sql.Open("sqlite", "file::memory:")
	if err != nil {
		return nil, nil, err
	}
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(bg)
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	return db, conn, nil
}

// Create builds a new, empty store for path with header h and data key.
// Nothing is written until Save.
func Create(path string, h Header, key []byte) (*Store, error) {
	db, conn, err := openMemory()
	if err != nil {
		return nil, err
	}
	s := &Store{Path: path, Header: h, key: key, db: db, conn: conn, touched: map[int64]bool{}}
	if err := s.prepare(); err != nil {
		s.Close()
		return nil, err
	}
	_, err = s.conn.ExecContext(bg,
		"insert into meta(key, value) values ('schema_version', ?), ('created_at', ?), ('key_id', ?)",
		strconv.Itoa(schemaVersion), time.Now().UTC().Format(time.RFC3339), KeyIDString(h.KeyID))
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// Load opens the sealed store at path with key and loads it into memory.
func Load(path string, key []byte) (*Store, error) {
	file, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	h, plain, err := Open(file, key)
	if err != nil {
		return nil, err
	}
	db, conn, err := openMemory()
	if err != nil {
		return nil, err
	}
	s := &Store{Path: path, Header: h, key: key, db: db, conn: conn, touched: map[int64]bool{}}
	if err := s.conn.Raw(func(dc any) error { return dc.(serializer).Deserialize(plain) }); err != nil {
		s.Close()
		return nil, fmt.Errorf("load database image: %w", err)
	}
	var v string
	if err := s.conn.QueryRowContext(bg, "select value from meta where key = 'schema_version'").Scan(&v); err != nil {
		s.Close()
		return nil, ErrSchema
	}
	var migrate []func() error
	switch v {
	case "1":
		migrate = []func() error{s.migrateV1, s.migrateV2, s.migrateV3, s.migrateV4}
	case "2":
		migrate = []func() error{s.migrateV2, s.migrateV3, s.migrateV4}
	case "3":
		migrate = []func() error{s.migrateV3, s.migrateV4}
	case "4":
		migrate = []func() error{s.migrateV4}
	case strconv.Itoa(schemaVersion):
	default:
		s.Close()
		return nil, fmt.Errorf("%w: version %s", ErrSchema, v)
	}
	for _, step := range migrate {
		if err := step(); err != nil {
			s.Close()
			return nil, fmt.Errorf("migrate store schema: %w", err)
		}
	}
	if err := s.prepare(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// migrateV1 upgrades a version-1 image in memory: entries gain the
// ownership columns. The next Save writes the upgraded image back.
func (s *Store) migrateV1() error {
	return s.exec(
		"alter table entries add column uid integer",
		"alter table entries add column gid integer",
		"alter table entries add column owner text",
		"alter table entries add column grp text",
		"update meta set value = '2' where key = 'schema_version'",
	)
}

// migrateV2 upgrades a version-2 image in memory to version 3. It rebuilds
// entries with foreign keys off, so dropping the old table removes no
// version; it links each logged save to the one before it; and it marks every
// live entry changed, so the first logged save records a full baseline.
func (s *Store) migrateV2() error {
	if err := s.exec(
		"pragma foreign_keys = off",
		"create table entries_v3(id integer primary key, target text not null, mode integer not null, host text not null default '', uid integer, gid integer, owner text, grp text, removed integer not null default 0)",
		"insert into entries_v3(id, target, mode, host, uid, gid, owner, grp) select id, target, mode, host, uid, gid, owner, grp from entries",
		"drop table entries",
		"alter table entries_v3 rename to entries",
		"create table if not exists saves(id text primary key, generation integer not null, host text not null, at text not null, action text not null)",
		"alter table saves add column parent text not null default ''",
		"alter table saves add column user text not null default ''",
		"alter table saves add column message text not null default ''",
		`update saves set parent = coalesce((select p.id from saves p where p.generation < saves.generation order by p.generation desc limit 1), '')`,
		"update meta set value = '3' where key = 'schema_version'",
	); err != nil {
		return err
	}
	ids, err := s.entryIDs("select id from entries")
	if err != nil {
		return err
	}
	for _, id := range ids {
		s.touched[id] = true
	}
	return nil
}

// migrateV3 upgrades a version-3 image in memory to version 4: versions gain
// the purged flag, unset for every existing version.
func (s *Store) migrateV3() error {
	return s.exec(
		"alter table versions add column purged integer not null default 0",
		"update meta set value = '4' where key = 'schema_version'",
	)
}

// migrateV4 upgrades a version-4 image in memory to version 5: the store
// gains merged_saves, which prepare creates, so only the version changes.
func (s *Store) migrateV4() error {
	return s.exec("update meta set value = '5' where key = 'schema_version'")
}

// exec runs each statement in order and stops at the first error.
func (s *Store) exec(stmts ...string) error {
	for _, stmt := range stmts {
		if _, err := s.conn.ExecContext(bg, stmt); err != nil {
			return err
		}
	}
	return nil
}

// entryIDs returns the ids that query selects.
func (s *Store) entryIDs(query string, args ...any) ([]int64, error) {
	rows, err := s.conn.QueryContext(bg, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SchemaVersion reports the schema version of the loaded image.
func (s *Store) SchemaVersion() (int, error) {
	var v string
	if err := s.conn.QueryRowContext(bg, "select value from meta where key = 'schema_version'").Scan(&v); err != nil {
		return 0, err
	}
	return strconv.Atoi(v)
}

// WriterVersion returns the program version recorded by the last writer that
// sets it, or "" when the store has none. An older build saves the store
// without changing the row, so the value can predate the last save.
func (s *Store) WriterVersion() (string, error) {
	var v string
	err := s.conn.QueryRowContext(bg, "select value from meta where key = 'writer_version'").Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetWriterVersion records v as the writer version in the loaded image; the
// next Save writes it. It rejects an empty or multi-line value.
func (s *Store) SetWriterVersion(v string) error {
	if v == "" || strings.ContainsAny(v, "\r\n") {
		return fmt.Errorf("set writer version %q: want one non-empty line", v)
	}
	_, err := s.conn.ExecContext(bg,
		"insert into meta(key, value) values ('writer_version', ?) on conflict(key) do update set value = excluded.value", v)
	return err
}

func (s *Store) prepare() error {
	if _, err := s.conn.ExecContext(bg, "pragma foreign_keys = on"); err != nil {
		return err
	}
	_, err := s.conn.ExecContext(bg, schemaSQL)
	return err
}

// Save seals the database image and writes it to Path atomically. The
// generation advances by one on success. It returns ErrUnrecorded while
// entry changes or merged saves wait for SaveLogged to record them.
func (s *Store) Save() error {
	if len(s.touched) > 0 || len(s.merged) > 0 {
		return fmt.Errorf("save %s: %d %w", s.Path, len(s.touched)+len(s.merged), ErrUnrecorded)
	}
	return s.write()
}

// write seals the database image and writes it to Path atomically. After a
// purge it first rebuilds the image with VACUUM, so no freed page keeps
// purged bytes.
func (s *Store) write() error {
	if s.vacuum {
		if err := s.exec("vacuum"); err != nil {
			return fmt.Errorf("vacuum purged content: %w", err)
		}
	}
	var plain []byte
	if err := s.conn.Raw(func(dc any) error {
		var e error
		plain, e = dc.(serializer).Serialize()
		return e
	}); err != nil {
		return fmt.Errorf("serialize database: %w", err)
	}
	next := s.Header
	next.Generation = s.Header.Generation + 1
	file, err := Seal(next, s.key, plain)
	if err != nil {
		return err
	}
	if err := WriteAtomic(s.Path, file, s.Header.Generation); err != nil {
		return err
	}
	s.Header = next
	s.vacuum = false
	return nil
}

// SaveInfo describes one logged save: the Mac and OS user that made it, the
// action that ran, a free-text message giving the reason, and the time.
type SaveInfo struct {
	Host    string
	User    string
	Action  string
	Message string
	At      time.Time
}

// SaveRecord is one row of the save log: one logged save of the store. Parent
// is the id of the save before it in this store, "" for the first.
type SaveRecord struct {
	ID         string
	Generation uint64
	Parent     string
	Host       string
	User       string
	At         time.Time
	Action     string
	Message    string
}

// SaveLogged saves the store like Save and adds a save-log row for info,
// with a fresh random id and the current head save as its parent. It also
// records the state of every entry changed since the last logged save, and
// the other copy's saves that a merge took in. The log keeps every row. It returns the row written. On failure nothing reaches
// the file and the loaded image drops the new rows.
func (s *Store) SaveLogged(info SaveInfo) (SaveRecord, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return SaveRecord{}, err
	}
	parent, err := s.head()
	if err != nil {
		return SaveRecord{}, err
	}
	r := SaveRecord{
		ID:         hex.EncodeToString(raw[:]),
		Generation: s.Header.Generation + 1,
		Parent:     parent,
		Host:       info.Host,
		User:       info.User,
		At:         info.At.UTC().Truncate(time.Second),
		Action:     info.Action,
		Message:    info.Message,
	}
	_, hadHistory, err := s.historyStart()
	if err != nil {
		return SaveRecord{}, err
	}
	undo := func(cause error) (SaveRecord, error) {
		s.conn.ExecContext(bg, "delete from merged_saves where merge_id = ?", r.ID)
		s.conn.ExecContext(bg, "delete from save_entries where save_id = ?", r.ID)
		s.conn.ExecContext(bg, "delete from saves where id = ?", r.ID)
		if !hadHistory {
			s.conn.ExecContext(bg, "delete from meta where key = 'history_from'")
		}
		return SaveRecord{}, cause
	}
	if _, err := s.conn.ExecContext(bg,
		"insert into saves(id, generation, parent, host, user, at, action, message) values (?, ?, ?, ?, ?, ?, ?, ?)",
		r.ID, int64(r.Generation), r.Parent, r.Host, r.User, r.At.Format(time.RFC3339), r.Action, r.Message); err != nil {
		return undo(err)
	}
	for id := range s.touched {
		if _, err := s.conn.ExecContext(bg, `insert into save_entries(save_id, entry_id, target, mode, host, uid, gid, owner, grp, removed, version_id)
			select ?, e.id, e.target, e.mode, e.host, e.uid, e.gid, e.owner, e.grp, e.removed,
				(select v.id from versions v where v.entry_id = e.id order by v.generation desc limit 1)
			from entries e where e.id = ?`, r.ID, id); err != nil {
			return undo(err)
		}
	}
	for _, id := range s.merged {
		if _, err := s.conn.ExecContext(bg, "insert into merged_saves(save_id, merge_id) values (?, ?)", id, r.ID); err != nil {
			return undo(err)
		}
	}
	if !hadHistory {
		if _, err := s.conn.ExecContext(bg, "insert into meta(key, value) values ('history_from', ?)", r.ID); err != nil {
			return undo(err)
		}
	}
	if err := s.write(); err != nil {
		return undo(err)
	}
	s.touched = map[int64]bool{}
	s.merged = nil
	return r, nil
}

// head returns the id of the newest logged save, "" when the log is empty.
func (s *Store) head() (string, error) {
	var id string
	err := s.conn.QueryRowContext(bg, "select id from saves order by generation desc limit 1").Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// historyStart returns the generation of the first save that recorded every
// entry's state. ok is false before such a save exists.
func (s *Store) historyStart() (gen uint64, ok bool, err error) {
	var g int64
	err = s.conn.QueryRowContext(bg,
		"select s.generation from meta m join saves s on s.id = m.value where m.key = 'history_from'").Scan(&g)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return uint64(g), true, nil
}

// LookupSave reports whether the save log holds the row with id, and the
// oldest generation the log still holds, 0 when the log is empty. It reads
// only this store's own save rows: a save that a merge took in from another
// copy is not one, though CheckLastSave counts it as in the store.
func (s *Store) LookupSave(id string) (found bool, oldest uint64, err error) {
	var n int
	if err := s.conn.QueryRowContext(bg, "select count(*) from saves where id = ?", id).Scan(&n); err != nil {
		return false, 0, err
	}
	var low sql.NullInt64
	if err := s.conn.QueryRowContext(bg, "select min(generation) from saves").Scan(&low); err != nil {
		return false, 0, err
	}
	return n > 0, uint64(low.Int64), nil
}

// Close releases the in-memory database without writing anything.
func (s *Store) Close() error {
	var first error
	if s.conn != nil {
		first = s.conn.Close()
		s.conn = nil
	}
	if s.db != nil {
		if err := s.db.Close(); first == nil {
			first = err
		}
		s.db = nil
	}
	return first
}

const entryColumns = "id, target, mode, host, uid, gid, owner, grp, removed"

// scanEntry reads one row of entryColumns.
func scanEntry(row interface{ Scan(...any) error }) (Entry, error) {
	var e Entry
	var mode, removed int64
	var uid, gid sql.NullInt64
	var owner, group sql.NullString
	if err := row.Scan(&e.ID, &e.Target, &mode, &e.Host, &uid, &gid, &owner, &group, &removed); err != nil {
		return Entry{}, err
	}
	e.Mode = os.FileMode(mode)
	e.Removed = removed != 0
	e.Ownership = UnknownOwnership
	if uid.Valid && gid.Valid {
		e.Ownership = Ownership{UID: uid.Int64, GID: gid.Int64, Owner: owner.String, Group: group.String}
	}
	return e, nil
}

func (s *Store) listEntries(where string) ([]Entry, error) {
	rows, err := s.conn.QueryContext(bg, "select "+entryColumns+" from entries "+where+" order by target, host, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Entries lists every live entry ordered by target, then host. Removed
// entries are left out.
func (s *Store) Entries() ([]Entry, error) {
	return s.listEntries("where removed = 0")
}

// AllEntries lists every entry, removed ones included, ordered by target,
// then host.
func (s *Store) AllEntries() ([]Entry, error) {
	return s.listEntries("")
}

// hasEntry reports whether a live entry other than except holds target and
// host.
func (s *Store) hasEntry(target, host string, except int64) (bool, error) {
	var n int
	if err := s.conn.QueryRowContext(bg, "select count(*) from entries where target = ? and host = ? and removed = 0 and id <> ?",
		target, host, except).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// changed runs an update for entry id and marks it changed when the update
// succeeds.
func (s *Store) changed(id int64, query string, args ...any) error {
	if _, err := s.conn.ExecContext(bg, query, args...); err != nil {
		return err
	}
	s.touched[id] = true
	return nil
}

// AddEntry registers target with mode, host ("" for every Mac), and
// ownership. It returns ErrExists when a live entry already holds that target
// and host.
func (s *Store) AddEntry(target string, mode os.FileMode, host string, own Ownership) (Entry, error) {
	exists, err := s.hasEntry(target, host, 0)
	if err != nil {
		return Entry{}, err
	}
	if exists {
		return Entry{}, ErrExists
	}
	args := append([]any{target, int64(mode.Perm()), host}, ownerArgs(own)...)
	res, err := s.conn.ExecContext(bg, "insert into entries(target, mode, host, uid, gid, owner, grp) values (?, ?, ?, ?, ?, ?, ?)", args...)
	if err != nil {
		return Entry{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Entry{}, err
	}
	s.touched[id] = true
	if !own.Known() {
		own = UnknownOwnership
	}
	return Entry{ID: id, Target: target, Mode: mode.Perm(), Host: host, Ownership: own}, nil
}

// ownerArgs renders ownership as SQL arguments, NULL when unknown.
func ownerArgs(own Ownership) []any {
	if !own.Known() {
		return []any{nil, nil, nil, nil}
	}
	return []any{own.UID, own.GID, own.Owner, own.Group}
}

// SetOwner records new ownership for an entry.
func (s *Store) SetOwner(id int64, own Ownership) error {
	args := append(ownerArgs(own), id)
	return s.changed(id, "update entries set uid = ?, gid = ?, owner = ?, grp = ? where id = ?", args...)
}

// SetHost rebinds an entry to host ("" for every Mac). It returns ErrExists
// when another live entry already holds that target and host.
func (s *Store) SetHost(id int64, host string) error {
	var target string
	if err := s.conn.QueryRowContext(bg, "select target from entries where id = ?", id).Scan(&target); err != nil {
		return err
	}
	exists, err := s.hasEntry(target, host, id)
	if err != nil {
		return err
	}
	if exists {
		return ErrExists
	}
	return s.changed(id, "update entries set host = ? where id = ?", host, id)
}

// SetTarget renames an entry's target and keeps its versions. It returns
// ErrExists when another live entry already holds that target for the same
// host.
func (s *Store) SetTarget(id int64, target string) error {
	var host string
	if err := s.conn.QueryRowContext(bg, "select host from entries where id = ?", id).Scan(&host); err != nil {
		return err
	}
	exists, err := s.hasEntry(target, host, id)
	if err != nil {
		return err
	}
	if exists {
		return ErrExists
	}
	return s.changed(id, "update entries set target = ? where id = ?", target, id)
}

// RemoveEntry marks a live entry removed. The entry keeps its versions and
// recorded states, so Restore can bring it back.
func (s *Store) RemoveEntry(id int64) error {
	res, err := s.conn.ExecContext(bg, "update entries set removed = 1 where id = ? and removed = 0", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("entry not found")
	}
	s.touched[id] = true
	return nil
}

// Purge erases the content and digest of every version of a removed entry
// and marks each version purged. The entry and its recorded states stay, so
// history still shows each change, but Restore refuses purged content. The
// next logged save records the purge and rebuilds the image, so the saved
// file holds no purged bytes. Purge refuses a live entry.
func (s *Store) Purge(entryID int64) error {
	e, err := scanEntry(s.conn.QueryRowContext(bg, "select "+entryColumns+" from entries where id = ?", entryID))
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("purge entry %d: entry not found", entryID)
	}
	if err != nil {
		return err
	}
	if !e.Removed {
		return fmt.Errorf("purge %s: entry is live; remove it first", e.Target)
	}
	if err := s.changed(entryID, "update versions set content = X'', sha256 = '', purged = 1 where entry_id = ?", entryID); err != nil {
		return err
	}
	s.vacuum = true
	return nil
}

// SetMode records a new file mode for an entry.
func (s *Store) SetMode(id int64, mode os.FileMode) error {
	return s.changed(id, "update entries set mode = ? where id = ?", int64(mode.Perm()), id)
}

// Latest returns the newest version of an entry. ok is false when the entry
// holds no version yet.
func (s *Store) Latest(entryID int64) (v Version, ok bool, err error) {
	var at string
	err = s.conn.QueryRowContext(bg,
		"select id, generation, sha256, content, captured_at, captured_on, purged from versions where entry_id = ? order by generation desc limit 1",
		entryID).Scan(&v.ID, &v.Generation, &v.SHA256, &v.Content, &at, &v.CapturedOn, &v.Purged)
	if errors.Is(err, sql.ErrNoRows) {
		return Version{}, false, nil
	}
	if err != nil {
		return Version{}, false, err
	}
	v.CapturedAt, _ = time.Parse(time.RFC3339, at)
	return v, true, nil
}

// Versions lists every stored version of an entry, oldest first.
func (s *Store) Versions(entryID int64) ([]Version, error) {
	rows, err := s.conn.QueryContext(bg,
		"select id, generation, sha256, content, captured_at, captured_on, purged from versions where entry_id = ? order by generation",
		entryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Version
	for rows.Next() {
		var v Version
		var at string
		if err := rows.Scan(&v.ID, &v.Generation, &v.SHA256, &v.Content, &at, &v.CapturedOn, &v.Purged); err != nil {
			return nil, err
		}
		v.CapturedAt, _ = time.Parse(time.RFC3339, at)
		out = append(out, v)
	}
	return out, rows.Err()
}

// VersionCount returns how many versions an entry holds.
func (s *Store) VersionCount(entryID int64) (int, error) {
	var n int
	err := s.conn.QueryRowContext(bg, "select count(*) from versions where entry_id = ?", entryID).Scan(&n)
	return n, err
}

// AddVersion records content as the next version of an entry, captured on
// host capturedOn.
func (s *Store) AddVersion(entryID int64, content []byte, capturedOn string) (Version, error) {
	if content == nil {
		content = []byte{} // an empty file is an empty blob, never NULL
	}
	var gen int64
	if err := s.conn.QueryRowContext(bg, "select coalesce(max(generation), 0) + 1 from versions where entry_id = ?", entryID).Scan(&gen); err != nil {
		return Version{}, err
	}
	v := Version{
		Generation: gen,
		SHA256:     Digest(content),
		Content:    content,
		CapturedAt: time.Now().UTC().Truncate(time.Second),
		CapturedOn: capturedOn,
	}
	res, err := s.conn.ExecContext(bg,
		"insert into versions(entry_id, generation, sha256, content, captured_at, captured_on) values (?, ?, ?, ?, ?, ?)",
		entryID, v.Generation, v.SHA256, v.Content, v.CapturedAt.Format(time.RFC3339), v.CapturedOn)
	if err != nil {
		return Version{}, err
	}
	v.ID, err = res.LastInsertId()
	if err == nil {
		s.touched[entryID] = true
	}
	return v, err
}

// Digest returns the hex SHA-256 of content, the identity used to detect drift.
func Digest(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// EntryState is one entry's recorded state at one logged save: its target,
// mode, host, ownership, removed flag, and the content version it held.
// VersionID is 0 when the entry held no content.
type EntryState struct {
	SaveID     string
	Generation uint64
	Entry
	VersionID int64
}

const stateQuery = `select s.id, s.generation, se.entry_id, se.target, se.mode, se.host, se.uid, se.gid, se.owner, se.grp, se.removed, se.version_id
	from save_entries se join saves s on s.id = se.save_id `

func (s *Store) states(where string, args ...any) ([]EntryState, error) {
	rows, err := s.conn.QueryContext(bg, stateQuery+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EntryState
	for rows.Next() {
		var st EntryState
		var gen, mode, removed int64
		var uid, gid, version sql.NullInt64
		var owner, group sql.NullString
		if err := rows.Scan(&st.SaveID, &gen, &st.ID, &st.Target, &mode, &st.Host, &uid, &gid, &owner, &group, &removed, &version); err != nil {
			return nil, err
		}
		st.Generation = uint64(gen)
		st.Mode = os.FileMode(mode)
		st.Removed = removed != 0
		st.VersionID = version.Int64
		st.Ownership = UnknownOwnership
		if uid.Valid && gid.Valid {
			st.Ownership = Ownership{UID: uid.Int64, GID: gid.Int64, Owner: owner.String, Group: group.String}
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// Saves lists every logged save, newest first.
func (s *Store) Saves() ([]SaveRecord, error) {
	rows, err := s.conn.QueryContext(bg,
		"select id, generation, parent, host, user, at, action, message from saves order by generation desc")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SaveRecord
	for rows.Next() {
		var r SaveRecord
		var gen int64
		var at string
		if err := rows.Scan(&r.ID, &gen, &r.Parent, &r.Host, &r.User, &at, &r.Action, &r.Message); err != nil {
			return nil, err
		}
		r.Generation = uint64(gen)
		r.At, _ = time.Parse(time.RFC3339, at)
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveEntries returns the state of every entry the save with id touched,
// ordered by target, then host.
func (s *Store) SaveEntries(id string) ([]EntryState, error) {
	return s.states("where s.id = ? order by se.target, se.host, se.entry_id", id)
}

// EntryHistory returns every recorded state of an entry, oldest first.
func (s *Store) EntryHistory(entryID int64) ([]EntryState, error) {
	return s.states("where se.entry_id = ? order by s.generation", entryID)
}

// recordedSave returns the generation of the save with id. It returns
// ErrNoHistory for a save older than the first save that recorded every
// entry's state.
func (s *Store) recordedSave(id string) (uint64, error) {
	var gen int64
	err := s.conn.QueryRowContext(bg, "select generation from saves where id = ?", id).Scan(&gen)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("save %s not found", id)
	}
	if err != nil {
		return 0, err
	}
	start, ok, err := s.historyStart()
	if err != nil {
		return 0, err
	}
	if !ok || uint64(gen) < start {
		return 0, fmt.Errorf("save %s: %w", id, ErrNoHistory)
	}
	return uint64(gen), nil
}

// EntriesAt returns the state of every entry as of the save with id,
// removed entries included and entries added after it left out, ordered by
// target, then host. It returns ErrNoHistory for a save older than the first
// save that recorded every entry's state.
func (s *Store) EntriesAt(id string) ([]EntryState, error) {
	gen, err := s.recordedSave(id)
	if err != nil {
		return nil, err
	}
	return s.states(`where s.generation = (select max(s2.generation) from save_entries se2 join saves s2 on s2.id = se2.save_id
		where se2.entry_id = se.entry_id and s2.generation <= ?) order by se.target, se.host, se.entry_id`, int64(gen))
}

// Restore returns an entry to its recorded state as of the save with id: its
// target, mode, host, ownership, and removed flag, plus its content as a new
// version when the content differs. The next logged save records the result.
// It returns ErrExists when another live entry holds the restored target and
// host, ErrNoContent when the entry held no content at that save but holds
// some now, ErrPurged when that save's content was purged, and ErrNoHistory
// for a save older than the recorded history. A refused restore changes
// nothing.
func (s *Store) Restore(entryID int64, id string) error {
	gen, err := s.recordedSave(id)
	if err != nil {
		return err
	}
	past, err := s.states(`where se.entry_id = ? and s.generation <= ? order by s.generation desc limit 1`, entryID, int64(gen))
	if err != nil {
		return err
	}
	if len(past) == 0 {
		return fmt.Errorf("entry %d has no recorded state at save %s", entryID, id)
	}
	want := past[0]
	latest, hasContent, err := s.Latest(entryID)
	if err != nil {
		return err
	}
	if want.VersionID == 0 && hasContent {
		return fmt.Errorf("restore entry %d to save %s: %w", entryID, id, ErrNoContent)
	}
	var content []byte
	var sum, capturedOn string
	if want.VersionID != 0 {
		var purged bool
		if err := s.conn.QueryRowContext(bg, "select content, sha256, captured_on, purged from versions where id = ?", want.VersionID).Scan(&content, &sum, &capturedOn, &purged); err != nil {
			return err
		}
		if purged {
			return fmt.Errorf("restore entry %d to save %s: %w", entryID, id, ErrPurged)
		}
	}
	if !want.Removed {
		exists, err := s.hasEntry(want.Target, want.Host, entryID)
		if err != nil {
			return err
		}
		if exists {
			return ErrExists
		}
	}
	removed := 0
	if want.Removed {
		removed = 1
	}
	args := append([]any{want.Target, int64(want.Mode.Perm()), want.Host}, ownerArgs(want.Ownership)...)
	args = append(args, removed, entryID)
	if err := s.changed(entryID, "update entries set target = ?, mode = ?, host = ?, uid = ?, gid = ?, owner = ?, grp = ?, removed = ? where id = ?", args...); err != nil {
		return err
	}
	if want.VersionID == 0 || (hasContent && latest.SHA256 == sum) {
		return nil
	}
	_, err = s.AddVersion(entryID, content, capturedOn)
	return err
}
