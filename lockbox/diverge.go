package lockbox

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ErrUnrelated reports two stores that share no logged save.
var ErrUnrelated = errors.New("stores share no logged save")

// ErrConflicts reports a merge that found conflicts without a chosen side.
var ErrConflicts = errors.New("merge has conflicts without a chosen side")

// ErrMerged reports a copy that was already merged once and has saves since.
var ErrMerged = errors.New("copy was already merged; set it aside")

// DivergenceReport describes where two copies of a store split: the newest
// save both hold, and the saves only each copy holds, newest first. Both
// lists are empty when the copies hold the same saves.
type DivergenceReport struct {
	Common SaveRecord
	OnlyA  []SaveRecord
	OnlyB  []SaveRecord
}

// held returns the ids of every save the store holds: its own logged saves
// and the other copies' saves that a merge took in.
func (s *Store) held(saves []SaveRecord) (map[string]bool, error) {
	ids := map[string]bool{}
	for _, r := range saves {
		ids[r.ID] = true
	}
	rows, err := s.conn.QueryContext(bg, "select save_id from merged_saves")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

// Divergence compares the save logs of two loaded copies of a store, such as
// a store and a sync conflict copy beside it. A save that a merge took in
// counts as held. It reads both and changes neither. It returns ErrUnrelated
// when the copies share no save.
func Divergence(a, b *Store) (DivergenceReport, error) {
	sa, err := a.Saves()
	if err != nil {
		return DivergenceReport{}, err
	}
	sb, err := b.Saves()
	if err != nil {
		return DivergenceReport{}, err
	}
	inA, err := a.held(sa)
	if err != nil {
		return DivergenceReport{}, err
	}
	inB, err := b.held(sb)
	if err != nil {
		return DivergenceReport{}, err
	}
	var rep DivergenceReport
	found := false
	for _, r := range sa {
		if !inB[r.ID] {
			rep.OnlyA = append(rep.OnlyA, r)
		} else if !found {
			rep.Common, found = r, true
		}
	}
	if !found {
		return DivergenceReport{}, ErrUnrelated
	}
	for _, r := range sb {
		if !inA[r.ID] {
			rep.OnlyB = append(rep.OnlyB, r)
		}
	}
	return rep, nil
}

// Side is the copy a merge keeps for one conflict.
type Side int

// The two sides of a merge conflict.
const (
	KeepThis  Side = iota + 1 // keep the store's entries
	KeepOther                 // apply the other copy's entry
)

// Conflict is one merge conflict. ThisID is the store entry involved, 0 when
// none; OtherID is the other copy's entry. Target and Host are where the
// other copy's entry would land. Key names the conflict in Merge's choices:
// "entry ID" when both copies changed one entry, or "target TARGET@HOST"
// when both hold one target and host. In TARGET and HOST, % is written %25
// and @ is written %40, so each target and host has its own key.
type Conflict struct {
	Key     string
	ThisID  int64
	OtherID int64
	Target  string
	Host    string
	Reason  string
}

// MergeResult lists each store entry a merge changed, in its final state,
// each conflict it found, and the other copy's saves it took in.
type MergeResult struct {
	Applied   []Entry
	Conflicts []Conflict
	Merged    []string
}

// keyEscaper writes % and @ so that the @ in a target key only separates
// the target from the host.
var keyEscaper = strings.NewReplacer("%", "%25", "@", "%40")

// targetKey returns the conflict key for a target collision on target and host.
func targetKey(target, host string) string {
	return "target " + keyEscaper.Replace(target) + "@" + keyEscaper.Replace(host)
}

// mergePlan is one other-copy entry to bring into the store. thisID is 0
// for an entry the other copy added after the split.
type mergePlan struct {
	thisID  int64
	other   Entry
	since   int64 // copy other versions above this per-entry generation
	purged  bool  // the other copy purged the entry: purge it here
	blocked int64 // live store entry holding the same target and host
}

// Merge applies to the store the changes a diverged copy holds since the
// newest save both share. It reads other and changes neither copy's file;
// the next logged save records the result and the other copy's saves. When
// one entry changed on both copies, or the other copy's entry would land on
// a target and host a live store entry holds, Merge reports a conflict and
// changes nothing until choices names a Side for every conflict key. A purge
// on either copy wins whatever the choice. It returns ErrUnrelated,
// ErrNoHistory, ErrMerged, or ErrConflicts when it cannot merge, and an empty
// result when the other copy holds nothing new.
func (s *Store) Merge(other *Store, choices map[string]Side) (MergeResult, error) {
	if len(s.merged) > 0 {
		return MergeResult{}, fmt.Errorf("merge %s: %w from the previous merge", other.Path, ErrUnrecorded)
	}
	rep, err := Divergence(s, other)
	if err != nil {
		return MergeResult{}, err
	}
	if len(rep.OnlyB) == 0 {
		return MergeResult{}, nil
	}
	if err := s.refuseRemerge(other); err != nil {
		return MergeResult{}, err
	}
	shared := rep.Common.ID
	if _, err := s.recordedSave(shared); err != nil {
		return MergeResult{}, err
	}
	if _, err := other.recordedSave(shared); err != nil {
		return MergeResult{}, err
	}
	at, err := other.EntriesAt(shared)
	if err != nil {
		return MergeResult{}, err
	}
	sharedAt := map[int64]EntryState{}
	for _, st := range at {
		sharedAt[st.ID] = st
	}
	thisChanged, err := touchedBy(s, rep.OnlyA)
	if err != nil {
		return MergeResult{}, err
	}
	otherChanged, err := touchedBy(other, rep.OnlyB)
	if err != nil {
		return MergeResult{}, err
	}

	var res MergeResult
	var changedConflicts []Conflict
	var plans []mergePlan
	purgeHere := map[int64]bool{}
	ids := sortedIDs(otherChanged)
	for _, id := range ids {
		oe, err := entryByID(other, id)
		if err != nil {
			return MergeResult{}, err
		}
		otherPurged, err := hasPurged(other, id)
		if err != nil {
			return MergeResult{}, err
		}
		st, isShared := sharedAt[id]
		if !isShared {
			if otherPurged {
				oe.Removed = true
			}
			plans = append(plans, mergePlan{other: oe, purged: otherPurged})
			continue
		}
		thisPurged, err := hasPurged(s, id)
		if err != nil {
			return MergeResult{}, err
		}
		if thisPurged {
			continue
		}
		if otherPurged {
			purgeHere[id] = true
			continue
		}
		since, err := versionGeneration(other, st.VersionID)
		if err != nil {
			return MergeResult{}, err
		}
		p := mergePlan{thisID: id, other: oe, since: since}
		if thisChanged[id] {
			same, err := sameEntry(s, other, id)
			if err != nil {
				return MergeResult{}, err
			}
			if same {
				continue
			}
			key := fmt.Sprintf("entry %d", id)
			switch choices[key] {
			case KeepThis:
				continue
			case KeepOther:
			default:
				changedConflicts = append(changedConflicts, Conflict{Key: key, ThisID: id, OtherID: id,
					Target: oe.Target, Host: oe.Host, Reason: "both copies changed this entry"})
			}
		}
		plans = append(plans, p)
	}

	// A plan lands on a target and host; a live store entry that keeps its
	// own state there blocks it. Skipping a plan for KeepThis leaves its
	// entry in place, where it can block another plan, so check again until
	// no plan drops out.
	var targetConflicts []Conflict
	for {
		planned := map[int64]bool{}
		for _, p := range plans {
			if p.thisID != 0 {
				planned[p.thisID] = true
			}
		}
		targetConflicts = nil
		var kept []mergePlan
		dropped := false
		for _, p := range plans {
			p.blocked = 0
			if p.other.Removed {
				kept = append(kept, p)
				continue
			}
			blocker, err := blockingEntry(s, p, planned, purgeHere)
			if err != nil {
				return MergeResult{}, err
			}
			if blocker == 0 {
				kept = append(kept, p)
				continue
			}
			key := targetKey(p.other.Target, p.other.Host)
			switch choices[key] {
			case KeepThis:
				dropped = true
			case KeepOther:
				p.blocked = blocker
				kept = append(kept, p)
			default:
				targetConflicts = append(targetConflicts, Conflict{Key: key, ThisID: blocker, OtherID: p.other.ID,
					Target: p.other.Target, Host: p.other.Host, Reason: "both copies hold this target and host"})
				kept = append(kept, p)
			}
		}
		plans = kept
		if !dropped {
			break
		}
	}
	res.Conflicts = append(changedConflicts, targetConflicts...)
	if len(res.Conflicts) > 0 {
		return res, fmt.Errorf("merge %s: %d %w", other.Path, len(res.Conflicts), ErrConflicts)
	}

	applied, err := s.applyMerge(other, plans, purgeHere)
	if err != nil {
		return MergeResult{}, err
	}
	res.Applied = applied
	for _, r := range rep.OnlyB {
		res.Merged = append(res.Merged, r.ID)
	}
	s.merged = append(s.merged, res.Merged...)
	return res, nil
}

// refuseRemerge returns ErrMerged when the store already took in some of the
// other copy's saves.
func (s *Store) refuseRemerge(other *Store) error {
	saves, err := other.Saves()
	if err != nil {
		return err
	}
	for _, r := range saves {
		var n int
		if err := s.conn.QueryRowContext(bg, "select count(*) from merged_saves where save_id = ?", r.ID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("merge %s: %w", other.Path, ErrMerged)
		}
	}
	return nil
}

// touchedBy returns the ids of the entries that the given saves of s touched.
func touchedBy(s *Store, saves []SaveRecord) (map[int64]bool, error) {
	out := map[int64]bool{}
	for _, r := range saves {
		states, err := s.SaveEntries(r.ID)
		if err != nil {
			return nil, err
		}
		for _, st := range states {
			out[st.ID] = true
		}
	}
	return out, nil
}

func sortedIDs(m map[int64]bool) []int64 {
	out := make([]int64, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func entryByID(s *Store, id int64) (Entry, error) {
	return scanEntry(s.conn.QueryRowContext(bg, "select "+entryColumns+" from entries where id = ?", id))
}

func hasPurged(s *Store, id int64) (bool, error) {
	var n int
	err := s.conn.QueryRowContext(bg, "select count(*) from versions where entry_id = ? and purged = 1", id).Scan(&n)
	return n > 0, err
}

// versionGeneration returns the per-entry generation of a version, 0 for none.
func versionGeneration(s *Store, versionID int64) (int64, error) {
	if versionID == 0 {
		return 0, nil
	}
	var gen int64
	err := s.conn.QueryRowContext(bg, "select generation from versions where id = ?", versionID).Scan(&gen)
	return gen, err
}

// sameEntry reports whether an entry ends in the same state with the same
// newest content on both copies.
func sameEntry(s, other *Store, id int64) (bool, error) {
	a, err := entryByID(s, id)
	if err != nil {
		return false, err
	}
	b, err := entryByID(other, id)
	if err != nil {
		return false, err
	}
	if a.Target != b.Target || a.Mode != b.Mode || a.Host != b.Host || a.Removed != b.Removed || a.Ownership != b.Ownership {
		return false, nil
	}
	va, okA, err := s.Latest(id)
	if err != nil {
		return false, err
	}
	vb, okB, err := other.Latest(id)
	if err != nil {
		return false, err
	}
	return okA == okB && va.SHA256 == vb.SHA256, nil
}

// blockingEntry returns the live store entry that keeps its own state at the
// plan's target and host, 0 when none does.
func blockingEntry(s *Store, p mergePlan, planned, purgeHere map[int64]bool) (int64, error) {
	ids, err := s.entryIDs("select id from entries where target = ? and host = ? and removed = 0 and id <> ?",
		p.other.Target, p.other.Host, p.thisID)
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if !planned[id] && !purgeHere[id] {
			return id, nil
		}
	}
	return 0, nil
}

// applyMerge carries out the plans inside a savepoint, so a failure leaves
// the loaded image as it was.
func (s *Store) applyMerge(other *Store, plans []mergePlan, purgeHere map[int64]bool) ([]Entry, error) {
	before := map[int64]bool{}
	for id := range s.touched {
		before[id] = true
	}
	vacuum := s.vacuum
	if err := s.exec("savepoint merge"); err != nil {
		return nil, err
	}
	fail := func(err error) ([]Entry, error) {
		s.exec("rollback to merge", "release merge")
		s.touched, s.vacuum = before, vacuum
		return nil, err
	}
	var changed []int64
	for _, id := range sortedIDs(purgeHere) {
		if err := s.changed(id, "update entries set removed = 1 where id = ?", id); err != nil {
			return fail(err)
		}
		if err := s.Purge(id); err != nil {
			return fail(err)
		}
		changed = append(changed, id)
	}
	// Free blocked targets and move shared entries before adding new ones.
	for _, p := range plans {
		if p.blocked != 0 {
			if err := s.RemoveEntry(p.blocked); err != nil {
				return fail(err)
			}
			changed = append(changed, p.blocked)
		}
	}
	// Take every moving entry out of the live set first, so two entries that
	// trade targets never collide halfway.
	for _, p := range plans {
		if p.thisID == 0 {
			continue
		}
		if err := s.changed(p.thisID, "update entries set removed = 1 where id = ?", p.thisID); err != nil {
			return fail(err)
		}
	}
	for _, p := range plans {
		if p.thisID == 0 {
			continue
		}
		if err := s.setState(p.thisID, p.other); err != nil {
			return fail(err)
		}
		if err := s.copyVersions(other, p.other.ID, p.thisID, p.since); err != nil {
			return fail(err)
		}
		changed = append(changed, p.thisID)
	}
	for _, p := range plans {
		if p.thisID != 0 {
			continue
		}
		id, err := s.insertEntry(p.other)
		if err != nil {
			return fail(err)
		}
		if err := s.copyVersions(other, p.other.ID, id, 0); err != nil {
			return fail(err)
		}
		changed = append(changed, id)
	}
	if err := s.exec("release merge"); err != nil {
		return fail(err)
	}
	var out []Entry
	for _, id := range changed {
		e, err := entryByID(s, id)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

// setState gives a store entry the other copy's target, mode, host,
// ownership, and removed flag.
func (s *Store) setState(id int64, e Entry) error {
	removed := 0
	if e.Removed {
		removed = 1
	}
	args := append([]any{e.Target, int64(e.Mode.Perm()), e.Host}, ownerArgs(e.Ownership)...)
	args = append(args, removed, id)
	return s.changed(id, "update entries set target = ?, mode = ?, host = ?, uid = ?, gid = ?, owner = ?, grp = ?, removed = ? where id = ?", args...)
}

// insertEntry adds the other copy's entry under a new id.
func (s *Store) insertEntry(e Entry) (int64, error) {
	removed := 0
	if e.Removed {
		removed = 1
	}
	args := append([]any{e.Target, int64(e.Mode.Perm()), e.Host}, ownerArgs(e.Ownership)...)
	args = append(args, removed)
	res, err := s.conn.ExecContext(bg, "insert into entries(target, mode, host, uid, gid, owner, grp, removed) values (?, ?, ?, ?, ?, ?, ?, ?)", args...)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	s.touched[id] = true
	return id, nil
}

// copyVersions copies the other copy's versions of otherID above generation
// since onto store entry id, each under the next free generation, keeping its
// content, digest, time, Mac, and purged flag.
func (s *Store) copyVersions(other *Store, otherID, id, since int64) error {
	versions, err := other.Versions(otherID)
	if err != nil {
		return err
	}
	for _, v := range versions {
		if v.Generation <= since {
			continue
		}
		content := v.Content
		if content == nil {
			content = []byte{}
		}
		purged := 0
		if v.Purged {
			purged = 1
		}
		if _, err := s.conn.ExecContext(bg, `insert into versions(entry_id, generation, sha256, content, captured_at, captured_on, purged)
			values (?, (select coalesce(max(generation), 0) + 1 from versions where entry_id = ?), ?, ?, ?, ?, ?)`,
			id, id, v.SHA256, content, v.CapturedAt.UTC().Format(time.RFC3339), v.CapturedOn, purged); err != nil {
			return err
		}
	}
	s.touched[id] = true
	return nil
}
