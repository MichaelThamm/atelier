package gallery

import "sort"

// Coverage compares an entry against the required inputs a module declares (its
// variables without a default) and reports two kinds of drift:
//
//   - uncovered: a required input missing from `requires`;
//   - stale: a `requires` entry the module no longer declares.
//
// Declared includes optional inputs recommended by the command. Both lists are
// sorted and empty when the entry is consistent.
func (e Entry) Coverage(required, declared []string) (uncovered, stale []string) {
	supplied := map[string]bool{}
	names := e.RequiresNames()
	for _, n := range names {
		supplied[n] = true
	}
	for _, r := range required {
		if !supplied[r] {
			uncovered = append(uncovered, r)
		}
	}
	declaredSet := make(map[string]bool, len(declared))
	for _, name := range declared {
		declaredSet[name] = true
	}
	for _, n := range names {
		if !declaredSet[n] {
			stale = append(stale, n)
		}
	}
	sort.Strings(uncovered)
	sort.Strings(stale)
	return uncovered, stale
}
