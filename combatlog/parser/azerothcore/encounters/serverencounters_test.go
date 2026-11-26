package encounters

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/Emyrk/chronicle/combatlog/parser/common/identifier"
	"github.com/Emyrk/chronicle/combatlog/parser/common/messages"
	"github.com/Emyrk/chronicle/combatlog/parser/guid"
	"github.com/Emyrk/chronicle/combatlog/parser/types"
	"github.com/Emyrk/chronicle/combatlog/parser/types/unitinfo"
	wotlkinstances "github.com/Emyrk/chronicle/combatlog/parser/wotlk/instances"
)

func TestUlduarServerEncounterNamesAreTheProgressionBosses(t *testing.T) {
	t.Parallel()

	names := slices.Collect(maps.Values(ServerEncounterNames(603)))
	require.ElementsMatch(t, wotlkinstances.UlduarProgressionBosses(nil), names)
}

func TestTrialOfTheCrusaderServerEncounterNamesAreTheProgressionBosses(t *testing.T) {
	t.Parallel()

	names := slices.Collect(maps.Values(ServerEncounterNames(649)))
	require.ElementsMatch(t, wotlkinstances.TrialOfTheCrusaderProgressionBosses(nil), names)
}

func TestInstanceDefinitionWinsOverServerUnitInfo(t *testing.T) {
	t.Parallel()

	creature := func(entry uint32) guid.GUID {
		return guid.GUID(0xF130000000000000 | uint64(entry)<<24 | 1)
	}
	idf := identifier.NewIdentifier(maps.Clone(wotlkinstances.UlduarHostiles()))
	hook := newInstanceHook(idf)
	unitInfo := func(id guid.GUID, name string, affiliation types.Affiliation, boss bool) {
		require.NoError(t, hook.ProcessMessage(false, uuid.Nil, &messages.Unit{
			MessageBase: messages.Base(time.Now()),
			Info:        unitinfo.Info{Guid: id, Name: name, Affiliation: affiliation, Boss: boss},
		}))
	}

	// Sif is friendly in the Ulduar definition, the server calls her a hostile boss
	sif := creature(33196)
	unitInfo(sif, "Sif", types.AffiliationHostile, true)
	require.Equal(t, types.AffiliationFriendly, idf.IdentifyUnit(sif).Affiliation)
	require.False(t, idf.IdentifyUnit(sif).Boss)

	// a unit the definition does not know is whatever the server says it is
	stranger := creature(999999)
	unitInfo(stranger, "Stranger", types.AffiliationHostile, true)
	require.Equal(t, types.AffiliationHostile, idf.IdentifyUnit(stranger).Affiliation)
	require.True(t, idf.IdentifyUnit(stranger).Boss)

	unitInfo(stranger, "Stranger", types.AffiliationFriendly, false)
	require.Equal(t, types.AffiliationFriendly, idf.IdentifyUnit(stranger).Affiliation)
}
