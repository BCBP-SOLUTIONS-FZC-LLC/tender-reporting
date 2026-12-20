package report

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOptionalIsLeftOutWhenUnsetAndNullWhenSetWithoutAValue(t *testing.T) {
	type doc struct {
		A Optional[string] `json:"a,omitzero"`
		B Optional[string] `json:"b,omitzero"`
		C Optional[string] `json:"c,omitzero"`
	}
	value := "x"

	raw, err := json.Marshal(doc{B: Optional[string]{Set: true}, C: Optional[string]{Set: true, Value: &value}})

	require.NoError(t, err)
	assert.JSONEq(t, `{"b":null,"c":"x"}`, string(raw))
}

func TestGroupKeyCarriesOnlyTheColumnOfTheGrouping(t *testing.T) {
	client := uuid.MustParse("0198c0a2-0000-7000-8000-000000000001")
	sector, region := "energy", "gcc"
	key := Key{ClientID: &client, Sector: &sector, Region: &region}

	cases := map[string]string{
		ByClient: `{"client_id":"` + client.String() + `"}`,
		BySector: `{"sector":"energy"}`,
		ByRegion: `{"region":"gcc"}`,
		ByAll:    `{}`,
	}
	for by, want := range cases {
		raw, err := json.Marshal(keyOf(by, key))
		require.NoError(t, err, by)
		assert.JSONEq(t, want, string(raw), by)
	}
}

func TestGroupKeyOfNoValueIsExplicitNull(t *testing.T) {
	raw, err := json.Marshal(keyOf(BySector, Key{}))

	require.NoError(t, err)
	assert.JSONEq(t, `{"sector":null}`, string(raw))
}

func TestGroupingOrdersByKeyWithNoValueLastAndKeepsEachKeysItemsTogether(t *testing.T) {
	a, b := uuid.MustParse("0198c0a2-0000-7000-8000-00000000000a"), uuid.MustParse("0198c0a2-0000-7000-8000-00000000000b")
	type item struct {
		key Key
		n   int
	}
	items := []item{{Key{ClientID: &b}, 1}, {Key{}, 2}, {Key{ClientID: &a}, 3}, {Key{ClientID: &b}, 4}, {Key{ClientID: &a}, 5}}

	groups := groupByKey(items, func(i item) Key { return i.key })

	require.Len(t, groups, 3)
	assert.Equal(t, a, *groups[0].key.ClientID)
	assert.Equal(t, []int{3, 5}, []int{groups[0].items[0].n, groups[0].items[1].n})
	assert.Equal(t, b, *groups[1].key.ClientID)
	assert.Equal(t, []int{1, 4}, []int{groups[1].items[0].n, groups[1].items[1].n})
	assert.Nil(t, groups[2].key.ClientID)
}

func TestGroupingByTheOtherColumnsOrdersThemToo(t *testing.T) {
	s1, s2 := "alpha", "beta"
	r1, r2 := "east", "west"
	items := []Key{{Sector: &s2, Region: &r1}, {Sector: &s1, Region: &r2}, {Sector: &s1, Region: &r1}, {Sector: &s1}}

	groups := groupByKey(items, func(k Key) Key { return k })

	require.Len(t, groups, 4)
	assert.Equal(t, r1, *groups[0].key.Region)
	assert.Equal(t, r2, *groups[1].key.Region)
	assert.Nil(t, groups[2].key.Region)
	assert.Equal(t, s2, *groups[3].key.Sector)
}
