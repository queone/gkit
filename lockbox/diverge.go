package lockbox

import "errors"

// ErrUnrelated reports two stores that share no logged save.
var ErrUnrelated = errors.New("stores share no logged save")

// DivergenceReport describes where two copies of a store split: the newest
// save both hold, and the saves only each copy holds, newest first. Both
// lists are empty when the copies hold the same saves.
type DivergenceReport struct {
	Common SaveRecord
	OnlyA  []SaveRecord
	OnlyB  []SaveRecord
}

// Divergence compares the save logs of two loaded copies of a store, such as
// a store and a sync conflict copy beside it. It reads both and changes
// neither. It returns ErrUnrelated when the copies share no save.
func Divergence(a, b *Store) (DivergenceReport, error) {
	sa, err := a.Saves()
	if err != nil {
		return DivergenceReport{}, err
	}
	sb, err := b.Saves()
	if err != nil {
		return DivergenceReport{}, err
	}
	inA := map[string]bool{}
	for _, r := range sa {
		inA[r.ID] = true
	}
	inB := map[string]bool{}
	for _, r := range sb {
		inB[r.ID] = true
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
