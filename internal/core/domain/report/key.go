// Package report builds the six analytics reports from the aggregates the store reads (LLD §2.5, §4.4): the grouping,
// the fewer-than-3 suppression, the money arithmetic and the base-currency total.
package report

import (
	"cmp"
	"encoding/json"
	"slices"

	"github.com/google/uuid"
)

// The groupings of the `by` parameter (LLD §4.4).
const (
	ByClient = "client"
	BySector = "sector"
	ByRegion = "region"
	ByAll    = "all"
)

// MinTenders is the smallest count a group, a currency entry or a breakdown entry shows (LLD §2.5, owner choice
// R1-18): below it the entry is suppressed for every reader.
const MinTenders = 3

// Optional is a JSON field that is left out when unset, null when set without a value, and the value otherwise.
type Optional[T any] struct {
	Set   bool
	Value *T
}

func (o Optional[T]) IsZero() bool { return !o.Set }

func (o Optional[T]) MarshalJSON() ([]byte, error) {
	if o.Value == nil {
		return []byte("null"), nil
	}
	return json.Marshal(*o.Value) //nolint:wrapcheck // a value of the package's own types
}

func some[T any](v *T) Optional[T] { return Optional[T]{Set: true, Value: v} }

// Key is the client, sector and region of one row. A column the grouping does not use stays nil.
type Key struct {
	ClientID *uuid.UUID
	Sector   *string
	Region   *string
}

// GroupKey is a group's key as the answer shows it: only the column of the grouping, null for a row with no value.
type GroupKey struct {
	ClientID Optional[uuid.UUID] `json:"client_id,omitzero"`
	Sector   Optional[string]    `json:"sector,omitzero"`
	Region   Optional[string]    `json:"region,omitzero"`
}

func keyOf(by string, k Key) GroupKey {
	switch by {
	case ByClient:
		return GroupKey{ClientID: some(k.ClientID)}
	case BySector:
		return GroupKey{Sector: some(k.Sector)}
	case ByRegion:
		return GroupKey{Region: some(k.Region)}
	}
	return GroupKey{}
}

type keyed[T any] struct {
	key   Key
	items []T
}

// groupByKey puts the items of one key together and orders the keys, a missing value last (LLD §4.4).
func groupByKey[T any](items []T, key func(T) Key) []keyed[T] {
	sorted := slices.Clone(items)
	slices.SortStableFunc(sorted, func(a, b T) int { return compareKeys(key(a), key(b)) })
	var out []keyed[T]
	for _, it := range sorted {
		k := key(it)
		if n := len(out); n > 0 && compareKeys(out[n-1].key, k) == 0 {
			out[n-1].items = append(out[n-1].items, it)
			continue
		}
		out = append(out, keyed[T]{key: k, items: []T{it}})
	}
	return out
}

func compareKeys(a, b Key) int {
	if c := compareNullsLast(uuidText(a.ClientID), uuidText(b.ClientID)); c != 0 {
		return c
	}
	if c := compareNullsLast(a.Sector, b.Sector); c != 0 {
		return c
	}
	return compareNullsLast(a.Region, b.Region)
}

func uuidText(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}

func compareNullsLast(a, b *string) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return cmp.Compare(*a, *b)
}
