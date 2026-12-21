package scheduler

import "slices"

// SQLite orders by last update, so receipt traffic alone could otherwise
// postpone the same ready run forever. Favor idle runs and rotate ties on a
// stable ring; preserve submission order on the initial sweep.
func FairOrder(ids []string, lastServed string, load map[string]int) []string {
	if lastServed == "" {
		return ids
	}
	slices.Sort(ids)
	pos, _ := slices.BinarySearch(ids, lastServed)
	if pos < len(ids) && ids[pos] == lastServed {
		pos++
	}
	ids = append(slices.Clone(ids[pos:]), ids[:pos]...)
	slices.SortStableFunc(ids, func(a, b string) int { return load[a] - load[b] })
	return ids
}
