package instances

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Emyrk/chronicle/combatlog/parser/common/characters/period"
	"github.com/Emyrk/chronicle/combatlog/parser/common/encounter"
	"github.com/Emyrk/chronicle/combatlog/parser/common/identifier"
	"github.com/Emyrk/chronicle/combatlog/parser/common/messages"
	"github.com/Emyrk/chronicle/combatlog/parser/common/parsectx"
	"github.com/Emyrk/chronicle/combatlog/parser/common/unitdb"
	"github.com/Emyrk/chronicle/combatlog/parser/guid"
	"github.com/Emyrk/chronicle/combatlog/parser/types/zone"
	"github.com/Emyrk/chronicle/database"
)

const (
	pullBossEntry uint32 = 900101
	pullAddEntry  uint32 = 900102

	pullBossIndex uint32 = 3
	pullBossName         = "Named Encounter"
)

// pullScript feeds a server-side instance with messages placed at offsets, in
// seconds, from a fixed start.
type pullScript struct {
	t    *testing.T
	h    *Hookable
	base time.Time

	player guid.GUID
	boss   guid.GUID
}

func newPullScript(t *testing.T) *pullScript {
	t.Helper()

	hostiles := make(map[uint32]Identity)
	LoadBosses(hostiles, map[uint32]string{pullBossEntry: "Server Boss"})
	LoadAdds(hostiles, map[uint32]string{pullAddEntry: "Server Add"})

	ctx := parsectx.WithType(context.Background(), database.LogTypeAzerothcore)
	h := NewHookable(ctx, slog.Default(), unitdb.New(), zone.Zone{Name: "test instance"}, InstanceParams{
		Name: "Test Instance",
		Idf:  identifier.NewIdentifier(hostiles),
	})
	h.SetServerEncounterNames(map[uint32]string{pullBossIndex: pullBossName})

	return &pullScript{
		t:      t,
		h:      h,
		base:   time.Date(2026, time.January, 1, 20, 0, 0, 0, time.UTC),
		player: guid.GUID(1),
		boss:   creatureGUID(pullBossEntry, 1),
	}
}

func (s *pullScript) at(sec float64) time.Time {
	return s.base.Add(time.Duration(sec * float64(time.Second)))
}

func (s *pullScript) send(m messages.Message) {
	s.t.Helper()
	require.NoError(s.t, s.h.Process(m))
}

func (s *pullScript) start(sec float64, index uint32) {
	s.t.Helper()
	s.send(&messages.ChronicleEncounterBoundary{MessageBase: messages.Base(s.at(sec)), Start: true, EncounterIndex: index})
}

func (s *pullScript) end(sec float64, index uint32, success bool) {
	s.t.Helper()
	s.send(&messages.ChronicleEncounterBoundary{MessageBase: messages.Base(s.at(sec)), EncounterIndex: index, Success: success})
}

func (s *pullScript) combat(sec float64, unit guid.GUID) {
	s.t.Helper()
	s.send(&messages.UnitCombatEnter{MessageBase: messages.Base(s.at(sec)), UnitGUID: unit, OtherGUID: s.player})
}

func (s *pullScript) damage(sec float64, caster, target guid.GUID) {
	s.t.Helper()
	s.send(&messages.Damage{MessageBase: messages.Base(s.at(sec)), Caster: &caster, Target: target, Amount: 1})
}

func (s *pullScript) slain(sec float64, victim guid.GUID) {
	s.t.Helper()
	s.send(&messages.Slain{MessageBase: messages.Base(s.at(sec)), Victim: victim})
}

func (s *pullScript) evade(sec float64, unit guid.GUID) {
	s.t.Helper()
	s.send(&messages.UnitEvade{MessageBase: messages.Base(s.at(sec)), UnitGUID: unit})
}

func (s *pullScript) despawn(sec float64, unit guid.GUID) {
	s.t.Helper()
	s.send(&messages.UnitDespawn{MessageBase: messages.Base(s.at(sec)), UnitGUID: unit})
}

func (s *pullScript) tick(sec float64) {
	s.t.Helper()
	s.send(messages.TimedOut(s.at(sec)))
}

func (s *pullScript) encounters() []encounter.Encounter {
	s.t.Helper()
	finalized, err := s.h.Finalize(context.Background())
	require.NoError(s.t, err)
	return finalized.Encounters
}

func lastEndState(t *testing.T, enc encounter.Encounter, id guid.GUID) period.EndState {
	t.Helper()
	hostile, ok := enc.Combat.Hostiles[id]
	require.True(t, ok, "unit is not part of the encounter")
	return hostile.Activity[len(hostile.Activity)-1].EndState
}

func TestServerPull_OneFightAcrossSilenceAndEmptyRoom(t *testing.T) {
	t.Parallel()

	s := newPullScript(t)
	firstAdd := creatureGUID(pullAddEntry, 1)
	secondAdd := creatureGUID(pullAddEntry, 2)

	s.start(0, pullBossIndex)
	s.combat(1, firstAdd)
	s.damage(5, s.player, firstAdd)
	s.slain(10, firstAdd)

	// nothing hostile is active until the boss shows up
	s.combat(30, s.boss)
	s.damage(31, s.player, s.boss)

	// the boss is left alone for well over a minute
	s.combat(60, secondAdd)
	s.damage(60, s.player, secondAdd)
	s.damage(110, s.player, secondAdd)
	s.damage(160, s.player, secondAdd)

	s.damage(170, s.player, s.boss)
	s.end(171, pullBossIndex, true)
	s.slain(171.01, s.boss)
	s.tick(173)

	encounters := s.encounters()
	require.Len(t, encounters, 1)
	enc := encounters[0]
	require.Equal(t, pullBossName, enc.Name)
	require.True(t, enc.Boss)
	require.Equal(t, encounter.KillTypeClean, enc.KillType, "an add alive at the kill must not make it partial")
	require.Empty(t, enc.Remaining)
	require.Equal(t, s.at(1), enc.Combat.Start)
	require.Equal(t, s.at(171.01), enc.Combat.End)
	require.Equal(t, period.EndStateSlain, lastEndState(t, enc, s.boss))
}

func TestServerPull_KillOfBossThatDoesNotDie(t *testing.T) {
	t.Parallel()

	s := newPullScript(t)
	s.start(0, pullBossIndex)
	s.combat(0, s.boss)
	s.damage(1, s.player, s.boss)
	s.damage(50, s.player, s.boss)
	s.damage(100, s.player, s.boss)
	s.end(100.5, pullBossIndex, true)

	// the boss turns friendly and leaves a while later
	s.despawn(115, s.boss)
	s.tick(120)

	encounters := s.encounters()
	require.Len(t, encounters, 1, "the boss leaving after the kill must not be a fight of its own")
	enc := encounters[0]
	require.Equal(t, encounter.KillTypeClean, enc.KillType)
	require.Equal(t, period.EndStateSlain, lastEndState(t, enc, s.boss))
	require.Equal(t, s.at(100.5), enc.Combat.End)
}

func TestServerPull_FailedPullEndsAtLastRaidCombat(t *testing.T) {
	t.Parallel()

	for name, closePull := range map[string]func(s *pullScript){
		"late end line": func(s *pullScript) { s.end(50, pullBossIndex, false) },
		"next start":    func(s *pullScript) { s.start(300, pullBossIndex) },
		"silence":       func(s *pullScript) { s.tick(100) },
		"end of log":    func(*pullScript) {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := newPullScript(t)
			add := creatureGUID(pullAddEntry, 1)

			s.start(0, pullBossIndex)
			s.combat(1, s.boss)
			s.damage(2, s.player, s.boss)
			s.damage(20, s.boss, s.player)
			s.slain(20, s.player)

			// creatures fighting each other after the raid is dead
			s.damage(25, add, s.boss)
			s.damage(40, add, s.boss)
			closePull(s)

			encounters := s.encounters()
			require.Len(t, encounters, 1)
			enc := encounters[0]
			require.Equal(t, pullBossName, enc.Name)
			require.Equal(t, encounter.KillTypeWipe, enc.KillType)
			require.Equal(t, s.at(1), enc.Combat.Start)
			require.Equal(t, s.at(20), enc.Combat.End)
		})
	}
}

func TestServerPull_DespawnOnWipeIsNotAKill(t *testing.T) {
	t.Parallel()

	s := newPullScript(t)
	s.start(0, pullBossIndex)
	s.combat(1, s.boss)
	s.damage(2, s.player, s.boss)
	s.slain(30, s.player)
	s.end(30.1, pullBossIndex, false)
	s.despawn(30.105, s.boss)
	s.evade(30.105, s.boss)
	s.tick(40)

	encounters := s.encounters()
	require.Len(t, encounters, 1)
	require.Equal(t, encounter.KillTypeWipe, encounters[0].KillType)
}

func TestServerPull_LateFailedEndAfterSilenceIsIgnored(t *testing.T) {
	t.Parallel()

	s := newPullScript(t)
	add := creatureGUID(pullAddEntry, 1)

	s.start(0, pullBossIndex)
	s.combat(1, s.boss)
	s.damage(2, s.player, s.boss)

	// the pull is long over when trash is pulled and its END line arrives
	s.combat(70, add)
	s.damage(71, s.player, add)
	s.end(75, pullBossIndex, false)
	s.slain(80, add)

	encounters := s.encounters()
	require.Len(t, encounters, 2)
	require.Equal(t, pullBossName, encounters[0].Name)
	require.Equal(t, encounter.KillTypeWipe, encounters[0].KillType)
	require.Equal(t, s.at(2), encounters[0].Combat.End)

	require.Equal(t, "Server Add", encounters[1].Name)
	require.False(t, encounters[1].Boss)
	require.Equal(t, encounter.KillTypeClean, encounters[1].KillType)
	require.Equal(t, s.at(80), encounters[1].Combat.End)
}

func TestServerPull_KillEndAfterSilenceFlipsTheClosedPull(t *testing.T) {
	t.Parallel()

	s := newPullScript(t)
	s.start(0, pullBossIndex)
	s.combat(1, s.boss)
	s.damage(2, s.player, s.boss)
	s.tick(70)
	s.end(80, pullBossIndex, true)
	s.tick(90)

	encounters := s.encounters()
	require.Len(t, encounters, 1)
	require.Equal(t, encounter.KillTypeClean, encounters[0].KillType)
}

func TestServerPull_BossStatesThatStartTogetherAreOneFight(t *testing.T) {
	t.Parallel()

	const drakeIndex = pullBossIndex + 1
	s := newPullScript(t)
	drake := creatureGUID(pullBossEntry, 2)

	s.start(0, pullBossIndex)
	s.combat(0, s.boss)
	s.start(0.5, drakeIndex)
	s.combat(0.5, drake)
	s.damage(1, s.player, s.boss)
	s.damage(30, s.player, drake)

	// the drake dying ends its own boss state, not the fight
	s.slain(40, drake)
	s.end(40, drakeIndex, true)
	s.damage(60, s.player, s.boss)
	s.slain(80, s.boss)
	s.end(80, pullBossIndex, true)
	s.tick(82)

	encounters := s.encounters()
	require.Len(t, encounters, 1)
	require.Equal(t, pullBossName, encounters[0].Name)
	require.Equal(t, encounter.KillTypeClean, encounters[0].KillType)
	require.Equal(t, s.at(0), encounters[0].Combat.Start)
	require.Equal(t, s.at(80), encounters[0].Combat.End)
}

func TestServerPull_SecondBossPulledOnTopOfTheFirst(t *testing.T) {
	t.Parallel()

	const otherIndex = pullBossIndex + 1
	s := newPullScript(t)
	otherBoss := creatureGUID(pullBossEntry, 2)

	s.start(0, pullBossIndex)
	s.combat(0, s.boss)
	s.damage(1, s.player, s.boss)

	s.start(20, otherIndex)
	s.combat(20, otherBoss)
	s.damage(21, s.player, otherBoss)

	// the first boss dies while the second one's pull is the open one
	s.slain(40, s.boss)
	s.end(40, pullBossIndex, true)
	s.damage(60, s.player, otherBoss)
	s.slain(80, otherBoss)
	s.end(80, otherIndex, true)
	s.tick(82)

	encounters := s.encounters()
	require.Len(t, encounters, 2)
	require.Equal(t, pullBossName, encounters[0].Name)
	require.Equal(t, encounter.KillTypeClean, encounters[0].KillType)
	require.Equal(t, encounter.KillTypeClean, encounters[1].KillType)
}

func TestServerPull_KillEndWithoutStartTakesTheActiveFight(t *testing.T) {
	t.Parallel()

	s := newPullScript(t)
	s.combat(0, s.boss)
	s.damage(1, s.player, s.boss)
	s.damage(50, s.player, s.boss)
	s.end(50.5, pullBossIndex, true)
	s.tick(52)

	encounters := s.encounters()
	require.Len(t, encounters, 1)
	require.Equal(t, pullBossName, encounters[0].Name)
	require.Equal(t, encounter.KillTypeClean, encounters[0].KillType)
	require.Equal(t, s.at(0), encounters[0].Combat.Start)
}

func TestServerPull_BossInCombatBeforeStartBelongsToThePull(t *testing.T) {
	t.Parallel()

	for name, lead := range map[string]float64{"short": 1.5, "first pull of a lockout": 14} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := newPullScript(t)
			s.combat(0, s.boss)
			s.damage(0.5, s.player, s.boss)
			s.start(lead, pullBossIndex)
			s.damage(lead+10, s.boss, s.player)
			s.end(lead+11, pullBossIndex, false)
			s.tick(lead + 20)

			encounters := s.encounters()
			require.Len(t, encounters, 1, "the seconds before START must not be an encounter of their own")
			require.Equal(t, pullBossName, encounters[0].Name)
			require.Equal(t, s.at(0), encounters[0].Combat.Start)
			require.Equal(t, s.at(lead+10), encounters[0].Combat.End)
		})
	}
}

func TestServerPull_TrashFoughtBeforeStartIsCutOff(t *testing.T) {
	t.Parallel()

	s := newPullScript(t)
	add := creatureGUID(pullAddEntry, 1)

	s.combat(0, add)
	s.damage(1, s.player, add)
	s.damage(25, s.player, add)

	s.start(30, pullBossIndex)
	s.combat(30, s.boss)
	s.damage(31, s.player, s.boss)
	s.slain(60, s.boss)
	s.end(60, pullBossIndex, true)
	s.tick(62)

	encounters := s.encounters()
	require.Len(t, encounters, 2)
	require.Equal(t, "Server Add", encounters[0].Name)
	require.Equal(t, s.at(0), encounters[0].Combat.Start)
	require.Equal(t, s.at(30), encounters[0].Combat.End)

	require.Equal(t, pullBossName, encounters[1].Name)
	require.Equal(t, s.at(30), encounters[1].Combat.Start)
	require.Equal(t, encounter.KillTypeClean, encounters[1].KillType)
}

func TestServerPull_RepullWithoutEndLine(t *testing.T) {
	t.Parallel()

	s := newPullScript(t)
	s.start(0, pullBossIndex)
	s.combat(0, s.boss)
	s.damage(1, s.player, s.boss)
	s.damage(20, s.boss, s.player)
	s.evade(22, s.boss)

	s.start(27, pullBossIndex)
	s.combat(27, s.boss)
	s.damage(28, s.player, s.boss)
	s.slain(90, s.boss)
	s.end(90, pullBossIndex, true)
	s.tick(92)

	encounters := s.encounters()
	require.Len(t, encounters, 2)
	require.Equal(t, encounter.KillTypeWipe, encounters[0].KillType)
	require.Equal(t, s.at(20), encounters[0].Combat.End)
	require.Contains(t, encounters[0].Combat.Hostiles, s.boss)

	require.Equal(t, encounter.KillTypeClean, encounters[1].KillType)
	require.Equal(t, s.at(27), encounters[1].Combat.Start)
	require.Contains(t, encounters[1].Combat.Hostiles, s.boss)
}

func TestServerPull_UnnamedIndexKeepsTheInferredName(t *testing.T) {
	t.Parallel()

	s := newPullScript(t)
	s.start(0, pullBossIndex+1)
	s.combat(0, s.boss)
	s.damage(1, s.player, s.boss)
	s.end(30, pullBossIndex+1, true)
	s.tick(32)

	encounters := s.encounters()
	require.Len(t, encounters, 1)
	require.Equal(t, "Server Boss", encounters[0].Name)
	require.Equal(t, encounter.KillTypeClean, encounters[0].KillType)
}

func TestServerLog_DespawnAndCreditWithoutPullLines(t *testing.T) {
	t.Parallel()

	t.Run("add that despawns is a reset", func(t *testing.T) {
		t.Parallel()

		s := newPullScript(t)
		add := creatureGUID(pullAddEntry, 1)
		s.combat(0, add)
		s.damage(1, s.player, add)
		s.despawn(5, add)

		encounters := s.encounters()
		require.Len(t, encounters, 1)
		require.Equal(t, encounter.KillTypeReset, encounters[0].KillType)
		require.Equal(t, period.EndStateReset, lastEndState(t, encounters[0], add))
	})

	t.Run("boss dies and its add despawns", func(t *testing.T) {
		t.Parallel()

		s := newPullScript(t)
		add := creatureGUID(pullAddEntry, 1)
		s.combat(0, s.boss)
		s.combat(0, add)
		s.damage(1, s.player, s.boss)
		s.slain(20, s.boss)
		s.despawn(20, add)

		encounters := s.encounters()
		require.Len(t, encounters, 1)
		require.Equal(t, encounter.KillTypeClean, encounters[0].KillType)
	})

	t.Run("boss that despawns alive is not killed", func(t *testing.T) {
		t.Parallel()

		s := newPullScript(t)
		s.combat(0, s.boss)
		s.damage(1, s.player, s.boss)
		s.despawn(20, s.boss)

		encounters := s.encounters()
		require.Len(t, encounters, 1)
		require.Equal(t, encounter.KillTypeReset, encounters[0].KillType)
	})

	t.Run("kill credit counts as the kill", func(t *testing.T) {
		t.Parallel()

		s := newPullScript(t)
		s.combat(0, s.boss)
		s.damage(1, s.player, s.boss)
		s.send(&messages.EncounterCredit{MessageBase: messages.Base(s.at(20)), UnitGUID: s.boss})
		s.despawn(35, s.boss)

		encounters := s.encounters()
		require.Len(t, encounters, 1)
		require.Equal(t, encounter.KillTypeClean, encounters[0].KillType)
		require.Equal(t, s.at(20), encounters[0].Combat.End)
	})
}

func TestServerPull_MarkerlessBoss(t *testing.T) {
	t.Parallel()

	const index uint32 = 0
	newScript := func(t *testing.T) *pullScript {
		s := newPullScript(t)
		s.h.SetServerEncounterNames(map[uint32]string{index: "Quiet Boss"})
		s.h.SetMarkerlessBosses(map[uint32]uint32{pullBossEntry: index})
		return s
	}

	t.Run("kill", func(t *testing.T) {
		t.Parallel()

		s := newScript(t)
		add := creatureGUID(pullAddEntry, 1)
		s.combat(0, add)
		s.damage(1, s.player, add)
		s.damage(40, s.player, add)

		s.combat(60, s.boss)
		s.damage(61, s.player, s.boss)
		s.slain(120, s.boss)
		s.tick(122)

		encounters := s.encounters()
		require.Len(t, encounters, 2)
		require.Equal(t, "Server Add", encounters[0].Name)
		require.Equal(t, s.at(60), encounters[0].Combat.End, "trash is cut off where the boss enters combat")
		require.Equal(t, "Quiet Boss", encounters[1].Name)
		require.Equal(t, encounter.KillTypeClean, encounters[1].KillType)
		require.Equal(t, s.at(120), encounters[1].Combat.End)
	})

	t.Run("wipe then kill", func(t *testing.T) {
		t.Parallel()

		s := newScript(t)
		s.combat(0, s.boss)
		s.damage(1, s.player, s.boss)
		s.damage(30, s.boss, s.player)
		s.evade(32, s.boss)

		s.combat(200, s.boss)
		s.damage(201, s.player, s.boss)
		s.slain(260, s.boss)
		s.tick(262)

		encounters := s.encounters()
		require.Len(t, encounters, 2)
		require.Equal(t, encounter.KillTypeWipe, encounters[0].KillType)
		require.Equal(t, s.at(30), encounters[0].Combat.End)
		require.Equal(t, encounter.KillTypeClean, encounters[1].KillType)
		require.Equal(t, s.at(200), encounters[1].Combat.Start)
	})

	t.Run("a real start line takes over", func(t *testing.T) {
		t.Parallel()

		s := newScript(t)
		s.combat(0, s.boss)
		s.start(1, index)
		s.damage(2, s.player, s.boss)
		s.damage(30, s.boss, s.player)
		s.evade(32, s.boss)
		s.end(32, index, false)

		// from here on only the script's own lines open a pull
		s.combat(200, s.boss)
		s.damage(201, s.player, s.boss)
		s.slain(260, s.boss)

		encounters := s.encounters()
		require.Len(t, encounters, 2)
		require.Equal(t, "Quiet Boss", encounters[0].Name)
		require.Equal(t, encounter.KillTypeWipe, encounters[0].KillType)
		require.Equal(t, "Server Boss", encounters[1].Name, "without a start line this is an inferred fight again")
	})
}
