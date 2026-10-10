package instances

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHostileFactoriesDoNotShareTheirMap(t *testing.T) {
	t.Parallel()

	source := map[uint32]Identity{1: {Name: "Defined"}}

	t.Run("FromMap", func(t *testing.T) {
		t.Parallel()

		factory := FromMap(source)
		first, second := factory(nil), factory(nil)
		first.AddEntryId(2, Identity{Name: "Seen in a log"})

		require.NotContains(t, second.HostileEntries(), uint32(2))
		require.NotContains(t, source, uint32(2))
	})

	t.Run("FromMaps", func(t *testing.T) {
		t.Parallel()

		factory := FromMaps(source)
		first, second := factory(), factory()
		first.AddEntryId(3, Identity{Name: "Seen in a log"})

		require.NotContains(t, second.HostileEntries(), uint32(3))
		require.NotContains(t, source, uint32(3))
	})
}
