package state

import (
	"cmp"
	"net/netip"
	"slices"
	"strconv"
)

// compareAddresses orders IP addresses by value, IPv4 first, and what is
// no address as text after them.
func compareAddresses(x, y string) int {
	a, errA := netip.ParseAddr(x)
	b, errB := netip.ParseAddr(y)
	switch {
	case errA == nil && errB == nil:
		return a.Compare(b)
	case errA == nil:
		return -1
	case errB == nil:
		return 1
	}
	return cmp.Compare(x, y)
}

// comparePrefixes orders prefixes by address, IPv4 first, then by length,
// and what is no prefix as text after them.
func comparePrefixes(x, y string) int {
	a, errA := netip.ParsePrefix(x)
	b, errB := netip.ParsePrefix(y)
	switch {
	case errA == nil && errB == nil:
		return cmp.Or(a.Addr().Compare(b.Addr()), cmp.Compare(a.Bits(), b.Bits()))
	case errA == nil:
		return -1
	case errB == nil:
		return 1
	}
	return cmp.Compare(x, y)
}

// sortedBy returns the entries of a list in the order of their keys.
func sortedBy(entries []map[string]any, key string, compare func(x, y string) int) []any {
	slices.SortStableFunc(entries, func(x, y map[string]any) int {
		return compare(x[key].(string), y[key].(string))
	})
	out := make([]any, len(entries))
	for i, e := range entries {
		out[i] = e
	}
	return out
}

// compareNumbers orders numbers by value, and what is no number as text
// after them.
func compareNumbers(x, y string) int {
	a, errA := strconv.ParseUint(x, 10, 64)
	b, errB := strconv.ParseUint(y, 10, 64)
	switch {
	case errA == nil && errB == nil:
		return cmp.Compare(a, b)
	case errA == nil:
		return -1
	case errB == nil:
		return 1
	}
	return cmp.Compare(x, y)
}
