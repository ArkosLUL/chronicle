package azerothcore

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Emyrk/chronicle/combatlog/parser/common/encounter"
)

const (
	pullLogStart int64 = 1791059739000

	pullLogPlayer = `0x00000000000013F1,"Dragon",0x548`

	ulduarFreya     = `0xF13000808A00181C,"Freya"`
	ulduarStonebark = `0xF130008092000427,"Elder Stonebark"`
	ulduarYogg      = `0xF150008208000617,"Yogg-Saron"`
	ulduarGuardian  = `0xF130008170000597,"Guardian of Yogg-Saron"`
	ulduarTentacle  = `0xF1300084AE000701,"Crusher Tentacle"`
	naxxPatchwerk   = `0xF130003E9C000001,"Patchwerk"`
)

// pullLog builds a server-side log from lines placed at millisecond offsets.
type pullLog struct {
	lines []string
}

func newPullLog(zoneInfo string) *pullLog {
	l := &pullLog{}
	l.add(0, `CHRONICLE_HEADER,"AzerothCore","3.3.5a",12340`)
	l.add(0, "CHRONICLE_ZONE_INFO,"+zoneInfo)
	return l
}

func (l *pullLog) add(offset int64, event string) {
	l.lines = append(l.lines, fmt.Sprintf("%d  %s", pullLogStart+offset, event))
}

// hit is a spell hit, source and target written as `guid,"name",flags`.
func (l *pullLog) hit(offset int64, source, target string) {
	l.add(offset, fmt.Sprintf(`SPELL_DAMAGE,%s,%s,1,"Test Spell",0x1,10,0,1,0,0,0,nil,nil,nil`, source, target))
}

func (l *pullLog) at(offset int64) time.Time {
	return time.UnixMilli(pullLogStart + offset)
}

func (l *pullLog) encounters(t *testing.T) []replayEncounter {
	t.Helper()
	encounters, err := parseReplayEncounters(strings.NewReader(strings.Join(l.lines, "\n")))
	require.NoError(t, err)
	return encounters
}

// Line order and timing follow a real hard mode kill: the script puts the
// elders in combat before Freya, and Freya never dies.
func TestServerPull_FreyaWithEldersIsNamedFreya(t *testing.T) {
	t.Parallel()

	l := newPullLog(`"Ulduar",603,7,"raid","NORMAL"`)
	l.add(470, `CHRONICLE_UNIT_INFO,`+ulduarFreya+`,83,0xa48,0x0000000000000000,5020200,"HOSTILE",true`)
	l.add(473, `CHRONICLE_ENCOUNTER_START,7,603,7`)
	l.add(474, `CHRONICLE_UNIT_INFO,`+ulduarStonebark+`,83,0xa48,0x0000000000000000,1050000,"HOSTILE",true`)
	l.add(474, `CHRONICLE_UNIT_COMBAT,`+ulduarStonebark+`,0x00000000000013F1,"Dragon"`)
	l.add(480, `CHRONICLE_UNIT_COMBAT,0xF130008091000426,"Elder Ironbranch",0x00000000000013F1,"Dragon"`)
	l.add(481, `CHRONICLE_UNIT_COMBAT,0xF13000809300057A,"Elder Brightleaf",0x00000000000013F1,"Dragon"`)
	l.add(482, `CHRONICLE_UNIT_COMBAT,`+ulduarFreya+`,0x00000000000013F1,"Dragon"`)
	l.hit(2_000, pullLogPlayer, ulduarFreya+",0xa48")
	l.hit(45_000, pullLogPlayer, ulduarFreya+",0xa48")
	l.hit(89_000, pullLogPlayer, ulduarFreya+",0xa48")
	l.add(90_000, `CHRONICLE_UNIT_DESPAWN,`+ulduarStonebark)
	l.add(90_002, `CHRONICLE_UNIT_DESPAWN,0xF130008091000426,"Elder Ironbranch"`)
	l.add(90_003, `CHRONICLE_UNIT_DESPAWN,0xF13000809300057A,"Elder Brightleaf"`)
	l.add(90_010, `CHRONICLE_ENCOUNTER_CREDIT,603,7,1,65074,1,767,"Freya",0,`+ulduarFreya)
	l.add(90_010, `CHRONICLE_ENCOUNTER_END,7,603,7,1`)
	l.add(105_000, `CHRONICLE_UNIT_DESPAWN,`+ulduarFreya)
	l.hit(110_000, pullLogPlayer, pullLogPlayer)

	encounters := l.encounters(t)
	require.Len(t, encounters, 1)
	enc := encounters[0]
	require.Equal(t, "Freya", enc.Name)
	require.True(t, enc.Boss)
	require.Equal(t, encounter.KillTypeClean, enc.KillType)
	require.Equal(t, l.at(474), enc.Combat.Start)
	require.Equal(t, l.at(90_010), enc.Combat.End)
}

// Yogg-Saron enters combat once, is left alone for minutes and dies in the
// last phase. The room is empty between the guardians and his arrival.
func TestServerPull_YoggSaronIsOneEncounter(t *testing.T) {
	t.Parallel()

	l := newPullLog(`"Ulduar",603,7,"raid","NORMAL"`)
	l.add(0, `CHRONICLE_ENCOUNTER_START,12,603,7`)
	l.add(1_000, `CHRONICLE_UNIT_INFO,0xF13000816E000341,"Sara",83,0xa18,0x0000000000000000,240000,"FRIENDLY",true`)
	l.add(2_000, `CHRONICLE_UNIT_COMBAT,`+ulduarGuardian+`,0x00000000000013F1,"Dragon"`)
	l.hit(5_000, pullLogPlayer, ulduarGuardian+",0xa48")
	l.add(9_000, `UNIT_DIED,`+pullLogPlayer+`,`+ulduarGuardian+`,0xa48`)

	l.add(30_000, `CHRONICLE_UNIT_INFO,`+ulduarYogg+`,83,0xa48,0x0000000000000000,52799120,"HOSTILE",true`)
	l.add(30_000, `CHRONICLE_UNIT_COMBAT,`+ulduarYogg+`,0x00000000000013F1,"Dragon"`)
	l.add(31_000, `CHRONICLE_UNIT_COMBAT,`+ulduarTentacle+`,0x00000000000013F1,"Dragon"`)
	for _, offset := range []int64{35_000, 80_000, 125_000, 170_000} {
		l.hit(offset, pullLogPlayer, ulduarTentacle+",0xa48")
	}
	l.add(171_000, `UNIT_DIED,`+pullLogPlayer+`,`+ulduarTentacle+`,0xa48`)

	l.hit(175_000, pullLogPlayer, ulduarYogg+",0xa48")
	l.hit(200_000, pullLogPlayer, ulduarYogg+",0xa48")
	l.add(200_563, `CHRONICLE_ENCOUNTER_CREDIT,603,7,0,33288,1,770,"Yogg-Saron",0,`+ulduarYogg)
	l.add(200_576, `CHRONICLE_ENCOUNTER_END,12,603,7,1`)
	l.add(200_577, `CHRONICLE_UNIT_DESPAWN,0xF130008462000624,"Brain of Yogg-Saron"`)
	l.add(200_578, `UNIT_DIED,0xF13000816E000341,"Sara",0xa18,0xF13000816E000341,"Sara",0xa18`)
	l.add(200_580, `UNIT_DIED,`+ulduarYogg+`,0xa18,`+ulduarYogg+`,0xa18`)
	l.hit(210_000, pullLogPlayer, pullLogPlayer)

	encounters := l.encounters(t)
	require.Len(t, encounters, 1)
	enc := encounters[0]
	require.Equal(t, "Yogg-Saron", enc.Name)
	require.Equal(t, encounter.KillTypeClean, enc.KillType)
	require.Equal(t, l.at(2_000), enc.Combat.Start)
	require.Equal(t, l.at(200_580), enc.Combat.End)
}

// Naxxramas has no boss index table. The pull still gets the server's result,
// the name stays the inferred one.
func TestServerPull_InstanceWithoutNameTableKeepsInferredName(t *testing.T) {
	t.Parallel()

	l := newPullLog(`"Naxxramas",533,9,"raid","NORMAL"`)
	l.add(0, `CHRONICLE_UNIT_INFO,`+naxxPatchwerk+`,83,0xa48,0x0000000000000000,4321800,"HOSTILE",true`)
	l.add(10, `CHRONICLE_ENCOUNTER_START,2,533,9`)
	l.add(20, `CHRONICLE_UNIT_COMBAT,`+naxxPatchwerk+`,0x00000000000013F1,"Dragon"`)
	l.hit(1_000, pullLogPlayer, naxxPatchwerk+",0xa48")
	l.hit(30_000, naxxPatchwerk+",0xa48", pullLogPlayer)
	l.add(32_000, `CHRONICLE_UNIT_EVADE,`+naxxPatchwerk+`,0`)

	encounters := l.encounters(t)
	require.Len(t, encounters, 1)
	enc := encounters[0]
	require.Equal(t, "Patchwerk", enc.Name)
	require.True(t, enc.Boss)
	require.Equal(t, encounter.KillTypeWipe, enc.KillType)
	require.Equal(t, l.at(30_000), enc.Combat.End)
}
