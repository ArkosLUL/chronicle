# Ulduar boss results: wrong kills, wipes and names

## Context

Ulduar raids on the local AzerothCore server are logged by `mod-chronicle` and parsed by the
self-hosted Chronicle app. Boss results are wrong: a Yogg-Saron kill shown as a wipe, short
pulls shown as kills, Algalon wipes shown as kills, a Freya fight labelled "Elder Stonebark".
An investigation of all 172 stored Ulduar runs (appendix) found that only General Vezax is
reported correctly.

Cause in one sentence: the server writes authoritative lines for every pull
(`CHRONICLE_ENCOUNTER_START,<bossIndex>,<map>,<instance>` and
`CHRONICLE_ENCOUNTER_END,<bossIndex>,<map>,<instance>,<success>`), but the parser uses them
only to cut fights and then guesses name and result from unit activity.

Goal: one stored encounter per server pull, named after the boss, with the server's result.
Fix the parser (repairs the stored logs after a re-parse) and the module (cleaner future logs).

Repos:
- Chronicle: `g:/DevStuff/GitHub/Chronicle/chronicle`, branch `windows-paths`, fork of
  `Emyrk/chronicle`. Governing doc `AGENTS.md`: minimal edits, tests use `t.Parallel()`,
  `make lint` and `make test` must pass. Paths in Part A are relative to `combatlog/parser/`.
- Module: `g:/DevStuff/GitHub/azerothcore-wotlk-pb/modules/mod-chronicle`, own git repo
  (origin `Emyrk/mod-chronicle`, 2 local commits ahead, uncommitted edits in `README.md` and
  `src/ChronicleLogs_SC.cpp` that must survive). The parent repo's `AGENTS.md` applies: read
  `.agents/docs/cpp-guidelines.md` before editing C++, do not configure or build unless asked,
  4-space indent, max 120 columns. `modules/` is gitignored by the parent, so search with the
  flag that includes ignored files. Working tree is CRLF with `core.autocrlf=true`; keep each
  file's existing line endings.

## Status (10 Oct 2026)

- **Part A (parser): done.** Steps A0 to A7 are implemented with unit tests. Tests (also with
  `-race`) and golangci-lint v2.6.2 pass for the touched packages; `make test` with Postgres
  was not run, the host has no Go toolchain and the checks ran in Docker containers.
- **Part B (module): edited, not built.** The changes are in the module's working tree,
  uncommitted, next to the owner's earlier uncommitted edits.
- **Part C steps 1 and 2 (app deploy, re-parse): done on 10 Oct 2026.** The app runs build
  `v1.0.9+50527908`. All 260 log groups with parsed raids were re-parsed with
  `chronicled resync --execute --limit=0 --workers=4 --target-version=v1.0.9
  --remote-url=http://localhost:4000` inside the app container (260 succeeded, 0 failed). That
  command cannot queue the ranking-run refresh, so `ranking_runs` is empty until the daily
  repair job runs or "Force Refresh Rankings" is pressed on the Admin Parsing page. Stored
  Ulduar kills now equal the server's: Ignis 8, Razorscale 7, XT-002 8, Assembly 6, Kologarn 7,
  Auriaya 7, Freya 6, Hodir 8, Mimiron 9, Thorim 5, Vezax 3, Yogg-Saron 3, Algalon 0 (29 wipes).
- **Part C step 3 (worldserver with the module change): rebuilt by the owner on 10 Oct 2026.**
  The image built at 17:04 UTC is running, the module loads and its ping to Chronicle succeeds.
  The new wipe END line is not confirmed in a real log yet: no instance was entered between
  the restart and the last check (18:11 UTC). The module changes are still uncommitted.

Replay of all 1,994 stored logs (`TestReplayServerLogs`), server pulls that became exactly one
encounter with the right name and result:

| | Before | After |
|---|---|---|
| All instances | 418 of 839 | 753 of 784 |
| Ulduar | 242 of 466 | 462 of 466 |
| Freya | 6 of 59 | 59 of 59 |
| Hodir | 23 of 32 | 32 of 32 |
| Mimiron | 61 of 70 | 70 of 70 |
| Thorim | 48 of 69 | 69 of 69 |
| Yogg-Saron | 15 of 63 | 63 of 63 |
| Algalon | 0 of 29 | 29 of 29 |

"Before" is today's parser with only step A1 applied. The pull count drops because boss states
that start together now count as one pull (rule B2).

The 31 pulls still off are in 5 logs:
- 3 logs (Naxxramas 14 Sep, AQ40 12 Sep, Ulduar 26 Sep 19:17) where many boss states flip within
  seconds or several bosses are fought at once. One open pull at a time cannot represent that.
- 1 Ulduar log where Kologarn entered combat and evaded 3 s before his START line, and nothing
  was fought after it: a 0 s inferred "Kologarn" fight and a pull without an encounter.
- 1 log with a pull in which no registered hostile ever entered combat.

Changes against the plan below:
- Rule B2 is new. Obsidian Sanctum showed that Sartharion's drakes report their own START in
  the same second as his.
- Rule D flips a closed pull to a kill also while another boss's pull is open.
- The replay matches a pull only to encounters that carry a server result, latest pull first.
- A5's third test covers the order real scripts produce: START, then combat enter.
- No test asserts the speedrun tracker directly. The tests assert that the boss's period ends
  `slain` at a server kill, which is what the tracker reads.

Left as is: units the server flags as boss but the Ulduar definition does not know (Kologarn's
arms) can still head an inferred boss fight outside a pull ("Right Arm").

## Decisions taken

- **Flame Leviathan is handled in the parser, not in the module.** This differs from the
  option text chosen earlier. Its script keeps boss state SPECIAL across wipes, so boss state
  cannot mark a pull. A module-side marker would need the boss id of a `BossAI`, which is
  private with no getter (`ScriptedCreature.h:543`); changing the script to IN_PROGRESS would
  alter doors, vehicle respawn and playerbot logic. The log already has what is needed:
  `CHRONICLE_UNIT_COMBAT` and `UNIT_DIED` of entry 33113. Only the parser can fix stored logs.
- **A failed pull is stored as `wipe`**, also when nobody died (same as the Blizzard-format
  path). A server kill is stored as `clean`, never `partial`.
- **Line formats stay unchanged.** Only the number of END lines grows.
- **Boss index table lives in the AzerothCore parser package**, not on `CommonFactory`, to keep
  the diff against upstream small.
- **Deploy order: parser first, module second.** Under today's parser the new END,0 lines would
  turn more wipes into kills (the Algalon mechanism, R2).
- No git commits, pushes or container rebuilds are part of this plan's automatic steps. Part C
  is run only on an explicit go-ahead at that point.

## Part A: Chronicle parser

All new behaviour is reached only through `messages.ChronicleEncounterBoundary`,
`messages.UnitDespawn`, the `LogBased` character or `AzerothCoreInstanceHook`, which exist only
for format `azerothcore-mod`. Other formats must not change.

### Rules

Constants: `encounterEndGrace = 500ms` (exists), `serverPullIdle = 60s`, `serverPullLead = 20s`.
A *raid-combat event* is a `messages.Damage` with a caster, not an evade, where exactly one of
caster and target satisfies `IdentifyUnit(..).CanBattle()`. Creature-versus-creature combat
between two hostiles does not count.

- **A. One fight per pull.** START(i) opens a pull. While it is open the explicit-encounter
  flag is set: the fight does not close when no hostile is active, and `LogBased` units do not
  time out.
- **B. Result.** END(i,1) for the open pull is a kill, closed after the 500 ms grace at the last
  message inside it. Every other close is a wipe.
- **B2. Boss states that start together.** A START for another boss index within 10 s
  (`serverPullJoin`) of the open pull's START joins that pull: its END line is ignored and the
  fight ends with the pull that opened first. Sartharion's drakes have boss states of their own
  and go in progress with him. Later STARTs of another index still close the open pull.
- **C. End of a failed pull.** It ends at its last raid-combat event. It is closed when the
  parser sees END(i,0), the next START of any index, or any message more than 60 s after the
  last raid-combat event (the finalize ticks of `drainOpenFight` cover end of log). With no
  raid combat the end is the fight start. Boss evade and despawn are not close triggers: they
  also occur inside kills, and Yogg-Saron phase 1 wipes have neither.
- **D. END without its pull being open.** END(i,0): ignore (a late END after an idle close).
  END(i,1) when the last pull closed without an END had index `i`: flip that completed fight to
  a kill. This also covers a second boss pulled on top of the first. Otherwise END(i,1) with no
  pull open and an active fight: that fight is the kill; name it for `i`, mark success, cut.
- **E. Name.** `AuthoritativeName = serverEncounterNames[map][index]`. No entry: today's
  inference names the fight and only the result is authoritative.
- **F. Despawn is not death.** `CHRONICLE_UNIT_DESPAWN` ends the unit's period with
  `EndStateReset`.
- **G. Nothing survives the close.** At every pull close, each hostile of the fight that is
  still active and whose current period started at or before the fight end is ended there:
  `EndStateSlain` on a kill if it is a statically registered boss (`Identity.Boss` with
  non-empty `EncounterName`), else `EndStateReset`. Periods that started after the end are left
  alone (re-pull within seconds).
- **H. Combat before START.** If an inferred fight is active at START, adopt it (no cut, it
  keeps its start) when it began at most 20 s earlier and contains an active hostile with
  `Identity.Boss`. Otherwise cut it at START as today.
- **I. Kill type.** Authoritative kill: `clean`, `Remaining = []`. Authoritative failure: `wipe`.

### Steps

Each step keeps lint and tests green and can be checked alone.

**A0. Replay test and baseline.** New `azerothcore/replay_test.go`, `TestReplayServerLogs`,
skipped unless `CHRONICLE_REPLAY_LOG_DIR` is set.
- Wiring as in production (`chronicle/logparse_parse.go:275-293`), DB-free:
  `parsectx.WithType(ctx, database.LogTypeAzerothcore)`,
  `registry.RegistryForFlavor(..., WoWFlavor{FlavorWrath, FlavorAzerothcore})`,
  `azerothcore.New` with `stubSpellDB{}`, `azerothcore/encounters.New`,
  `consumers.New(..).ConsumeAll`, then `Finalize` on every instance. Precedent:
  `TestZulFarrakBossEncounterRegression` (`azerothcore/parser_test.go:322`), which uses the
  client path and must not be copied for type and consumer.
- Files are named by UUID without extension. Peek two bytes; `0x1f 0x8b` means gzip (multi-
  member). Stream, do not load whole files.
- Pass 1 scans the file for START/END lines and builds pulls. Pass 2 parses. Each pull must
  match exactly one encounter starting in `[START - 20s, next marker)`. Checks: name equals the
  table; kill is `clean` and ends within `[END, END+500ms]`; failure is `wipe`, ends before the
  next marker and lasts under 20 minutes. Fail on an inferred boss encounter that overlaps a
  pull or starts within 60 s after a kill END.
- Output one table per file, then `t.Errorf`.
- Run it once on unchanged code and keep the output as the baseline. This also settles which of
  the appendix findings from older builds still occur today.

**A1. Per-instance boss table.** `common/instances/hostiles.go`: `FromMap` and `FromMaps`
return `identifier.NewIdentifier(maps.Clone(m))`. Fixes R11's leak and the unsynchronised map
write. Tests: two identifiers from one factory do not share writes; two Ulduar parses with
`CHRONICLE_UNIT_INFO` lines in parallel subtests.

**A2. Despawn and credit.**
- `common/messages/message.go`: `type UnitDespawn struct { MessageBase; UnitGUID guid.GUID }`
  next to `UnitEvade`.
- `azerothcore/parser.go`: `parseUnitDespawn` returns `*messages.UnitDespawn`. Correct the
  CREDIT field comment: `map, instance, creditType, creditEntry, difficulty, dbcId, "name",
  dungeonCompleted[, sourceGuid, "sourceName"]`.
- `wotlk/creatures/logbased.go` `Process`: own `UnitDespawn` or the owner's ends the period with
  `EndStateReset`; an `EncounterCredit` whose `UnitGUID` is this unit calls
  `c.Died("encounter credit", m)`, so bosses that yield still count as killed in instances
  without START/END.
- Tests: add that despawns ends `reset`; boss `UNIT_DIED` plus add despawn is `clean`; boss that
  despawns alive with no markers is not a kill.

**A3. Pull lifecycle (rules A, B, C, E, G, I).**
- `common/characters/lookup.go`: `SetExplicitEncounterActive(bool)` and
  `EndActive(m, reason, state, ids...)`, which ends the listed active characters and dispatches
  `ActivityChange` to hooks, so the speedrun tracker sees the kill before `FightEnded`
  (`rankings/speedrun.go:86-189`).
- `logbased.go`: call `HandleTimeout` only when `!c.Lookup().ExplicitEncounterActive()`, as
  `common/characters/common.go:64` does.
- New `common/instances/serverpull.go`: move the fork-local `encounterEndGrace`,
  `applyEncounterBoundary`, `settlePendingClose`, `cutFight` here and add
  `type serverPull struct { index uint32; lastCombat messages.Message }`, Hookable fields
  `serverPull` and `serverEncounterNames map[uint32]string`,
  `SetServerEncounterNames`, `openServerPull`, `closeServerPull(success, trigger, end)`,
  `trackServerPull(m)`.
- `hookable.go`: call `trackServerPull` beside `settlePendingClose` (line 521). In
  `fightEncounter` move the `AuthoritativeSuccess` block out of the `AuthoritativeName != ""`
  block (neutral for Blizzard logs, which always set both).
- New `azerothcore/encounters/serverencounters.go`: `serverEncounterNames` keyed by map id.
  Map 603: 0 Flame Leviathan, 1 Ignis the Furnace Master, 2 Razorscale, 3 XT-002 Deconstructor,
  4 Assembly of Iron, 5 Kologarn, 6 Auriaya, 7 Freya, 8 Hodir, 9 Mimiron, 10 Thorim,
  11 General Vezax, 12 Yogg-Saron, 13 Algalon the Observer (AzerothCore `ulduar.h:31-45`).
- `azerothcore/encounters/consumer.go` `New`: `inst.SetServerEncounterNames(serverEncounterNames[z.MapID])`.
- Tests, typed messages in `common/instances/serverpull_test.go`: one fight across more than
  60 s of silence and a zero-hostile gap; kill without a death is `clean` with the boss period
  `slain`; adds alive at END still `clean`; close by END,0, by next START, by idle and at end of
  log all end at the last raid-combat event; hostile-versus-hostile damage does not extend a
  wipe; no fight opens when the boss despawns 15 s after END; speedrun requirement met by END,1.
- Tests, inline log lines in `azerothcore/serverpull_test.go`: Freya with elders in combat
  first is named "Freya"; Yogg-Saron pull with a silent boss is one `clean` encounter; a
  Naxxramas (map 533) pull keeps its inferred name with the server result. One test asserts the
  table values equal `UlduarProgressionBosses(nil)` (`wotlk/instances/raids.go:843`).

**A4. Late END and END without START (rule D).** Add
`closedPull *closedServerPull{index uint32; fight int}` (index into `completedFights`), set on
a close by next START or idle, cleared on START. Tests: END,0 after an idle close leaves one
wipe and an untouched trash fight; END,1 with no pull and no fight flips the last pull;
END(8,1) with only an active fight names it "Hodir", `clean`.

**A5. Adoption at START (rule H)** in `openServerPull`. Tests: boss combat 1.5 s and 14 s before
START gives one encounter starting at `UNIT_COMBAT`; trash engaged 30 s before is cut at START;
boss evade, new `UNIT_COMBAT`, START 5 s later gives two encounters.

**A6. Static entries win.** `AzerothCoreInstanceHook.ProcessMessage`
(`azerothcore/encounters/consumer.go:56-87`): for entries already in the static table keep
`Affiliation`, `Boss`, `EncounterName`, `EncounterNameFn`; take the server name only when the
static one is empty. Unknown entries unchanged. Removes "Sif" and "Ironwork Cannon" as bosses
and keeps Thorim's arena combat hostile-versus-hostile for rule C. Test: `UNIT_INFO` for 33196
with `"hostile",true` leaves Sif friendly and not a boss. Check the replay diff for other
instances before keeping this step.

**A7. Flame Leviathan.** `markerlessBosses map[uint32]uint32` (33113 and 34003 to index 0), set
beside the names. `UNIT_COMBAT` of such a unit that is not already active acts as START(index);
its `UNIT_DIED` acts as END(index,1); wipes end by rule C. A real START for that index disables
the rule for the rest of the instance. One test per sentence.

### Reused, do not rebuild

`Characters.ExplicitEncounterActive()` and its guard (`hookable.go:777`);
`ongoingFight.AuthoritativeName` / `AuthoritativeSuccess` and `encounter.Fight`
(`common/encounter/encounter.go:92-95`) with their consumer (`hookable.go:1059-1071`);
`cutFight`, `periodsWithin`, `fightFloor`; `drainOpenFight` (`hookable.go:1109`).
Do not emit `messages.EncounterBoundary` for server logs: `lookup.go:200-216` resets every
active unit on it, and a `LogBased` unit cannot rejoin.

## Part B: mod-chronicle

Rule: an encounter is open exactly while the core's boss state is IN_PROGRESS. START and END
are the two edges; success is 1 only when it ends in DONE.

1. `src/Chronicle.h` / `src/Chronicle.cpp`, `InstanceTracker`: add
   `std::unordered_map<uint32, std::unordered_set<uint32>> _openEncounters` next to
   `_seenUnits`, guarded by `_mutex`. Add `WriteEncounterStart(Map*, uint32 bossId)` (insert the
   id, write START) and `WriteEncounterEnd(Map*, uint32 bossId, bool success)` (erase the id
   first and return if it was not open, then write END and flush). Erase in `RemoveInstance`,
   clear in `Shutdown`. Do not clear on idle rotation (`Chronicle.cpp:1734`, `:1791`): a pull
   that spans a rotation gets its END in the next segment, and Chronicle joins segments by
   instance token.
2. `src/ChronicleLogs_SC.cpp`, `OnBeforeSetBossState` (lines 467-490). The core calls it before
   validating (`InstanceScript.cpp:400-438`), so mirror the core:
   - `newState == oldState`: return.
   - `newState == IN_PROGRESS`: `WriteEncounterStart`.
   - `oldState != IN_PROGRESS`: return.
   - `newState == DONE` and the core will refuse it (a minion of `GetBossInfo(id)` is a world
     boss and alive, `InstanceScript.cpp:418-421`): return. Put this check in a file-local
     helper `IsDoneRefused(Map*, uint32)`.
   - otherwise `WriteEncounterEnd(instance, id, newState == DONE)`.
3. `README.md` rows for the two lines (around 64-65): START is "boss state changed to
   IN_PROGRESS"; END is "boss state left IN_PROGRESS; success 1 for DONE, 0 for any other
   state; written once per START". Add a short "Encounter markers" note: END can be later than
   the wipe (Yogg-Saron about 30 s), can land in the next file after rotation, and encounters
   that never use IN_PROGRESS (Flame Leviathan) get no markers.
4. Use targeted edits only. Afterwards `git diff` must still show the existing local hunks
   (`ChronicleLogs_SC.cpp` around 372 and 419-425, `README.md` line 177).

Resulting sequences: normal wipe `START … END,0, UNIT_EVADE[, UNIT_DESPAWN]`; Algalon wipe one
END,0 at FAIL, the following NOT_STARTED writes nothing; Yogg-Saron wipe END,0 about 30 s late;
instance load with saved states writes nothing (`InstanceScript.cpp:507-520`).

## Part C: deploy and re-parse (each on explicit go-ahead)

1. Chronicle: rebuild and restart the app container from the Chronicle repo
   (`docker compose -f compose.yml up --build -d app`). This also clears about 4,700 defunct
   `zcat` entries the investigation left in `chronicle-app-1`. Compose also recreates the
   Postgres, SpiceDB and OCR containers when their definition changed since they were created;
   data stays in the named volumes.
2. Re-parse. Either Admin, Logs (`/admin/logs`), "Select all visible logs", "Reparse Selected",
   50 per page (`POST /api/v1/admin/logs/reparse`, `api/admin.go:598`), or without a login:
   build the image with `GIT_TAG` set to the repo's latest tag and `GIT_COMMIT` to the commit
   (the default stamp `docker` is not a version the resync command can compare), then run
   `chronicled resync --execute --limit=0 --target-version=<tag> --remote-url=http://localhost:4000`
   inside the app container. It only picks log groups that already have parsed instances, and
   it does not refresh `ranking_runs` (see Status).
3. Module: from the AzerothCore repo `docker compose build ac-worldserver`, then
   `docker stop -t 90 ac-worldserver` and `docker compose up -d --no-deps ac-worldserver`. The
   90 s lets the module finish uploads. This disconnects players. Keep Chronicle running.

## Verification

- Unit tests: `go test -tags azerothcore ./combatlog/parser/...` (add `-race` if a C toolchain
  is present), then `make lint`, and `make test` where Postgres is available.
- Replay: copy the raw logs out once,
  `docker cp chronicle-app-1:/root/.chronicle/storage/raidlogs/logs G:\DevStuff\chronicle-replay\`
  (about 1 GB, outside both repos), then
  `CHRONICLE_REPLAY_LOG_DIR=G:/DevStuff/chronicle-replay/logs go test -tags azerothcore ./combatlog/parser/azerothcore -run TestReplayServerLogs -timeout 2h -parallel 2`.
  Do not scan logs inside the container again.
- Expected Ulduar totals from the server markers in the 172 runs: 408 pulls
  (index 1: 8, 2: 10, 3: 24, 4: 37, 5: 9, 6: 15, 7: 48, 8: 28, 9: 66, 10: 54, 11: 19, 12: 61,
  13: 29) and 77 kills (8, 7, 8, 6, 7, 7, 6, 8, 9, 5, 3, 3, 0). Two kills have an END without a
  START directly before it (rule D).
- After the re-parse, in Postgres (`chronicle-postgres-1`, db `chronicle`):
  `select e.name, e.kill_type, count(*) from log_instance_encounters e join log_instances i on i.id=e.instance_id where i.name='Ulduar' and e.boss group by 1,2 order by 1,2;`
  Expect kills equal to the list above, zero `partial`, no Algalon `clean`, no "Elder Stonebark"
  rows beyond the 3 standalone elder kills, no "Left Arm", "Right Arm", "Sanctum Sentry",
  "Sif", "Ironwork Cannon" boss rows.
- In the UI: the 9 Oct Yogg-Saron run shows one 10 min 21 s kill instead of 8 rows.
- Module, after the rebuild, in a 5-man with boss-state script (not Ulduar on a live lockout):
  `.instance setbossstate <id> 1` then `0` gives START, END,0; `1`, `2`, `0` gives one END,0;
  `0` then `3` on a fresh boss gives nothing; `1` then `3` gives END,1. Then one real wipe and
  kill.

## Not covered

- Hostile-versus-hostile trash fights outside a pull (Thorim arena before the pull) can still
  show as very long trash encounters.
- Speedrun proof for Mimiron's machines (inactive at END). Decide after the replay.
- Instance scripts that never use boss state (27 of 74) get no markers; only A1, A2 and A6
  reach them.
- A 60 s lull without raid combat inside a kill closes the pull early; rule D restores the kill
  but the duration is cut. Not seen in Ulduar.
- Ulduar instances are stored with empty difficulty and `max_players = 0`. Not investigated.

---

# Appendix: investigation

## How the evidence was gathered

All read-only.

- Stored results: Postgres in container `chronicle-postgres-1`, tables `log_instances`,
  `log_instance_encounters` (`name`, `kill_type` = clean | partial | wipe | reset, `boss`).
- Raw logs: gzip files in container `chronicle-app-1` under
  `/root/.chronicle/storage/raidlogs/logs/<log_file.id>`. `log_file.wow_log_id` =
  `log_instances.log_group_id`.
- Ground truth: the START/END lines in the raw log. Each START was paired with the next marker
  in the same file: END success=1 is a kill, END success=0 is a wipe, no END before the next
  START is a wipe. Every server pull was matched by time overlap to the stored boss encounters.

Scope: 172 Ulduar runs, 13 Aug to 9 Oct 2026, all in format `azerothcore-mod`, 577 stored boss
encounters.

Caveat: a log is parsed once, when uploaded. The current build (image built from `HEAD`
dd91c50a) went live on 4 Oct 2026 19:48 UTC. Only the 16 runs uploaded after that show today's
parser directly, and they contain only General Vezax, Yogg-Saron and Algalon. Results for the
other bosses come from older builds and are confirmed for today's code by reading the code
against the raw log. Step A0 replaces that with a re-run.

## Findings

### Confirmed on today's build (16 runs)

| Boss | Server says | Chronicle stored |
|---|---|---|
| General Vezax | 1 kill, 1 wipe | 1 clean, 1 wipe. Correct. |
| Yogg-Saron | 1 kill | 8 encounters, the last one "wipe". No kill. |
| Yogg-Saron | 19 wipes | 69 encounters. 3 of them "clean" (19 to 29 s), 1 "partial". |
| Algalon | 14 wipes (END success=0) | 14 "clean" kills, plus 15 extra "reset" encounters of 1 to 2 s. |
| Algalon | 1 pull with no END | 1 wipe. Correct. |

### All 172 runs (mixed builds)

| Boss | Server kills | Stored for those kills | Server wipes | Stored for those wipes |
|---|---|---|---|---|
| Ignis | 7 | 1 clean, 6 partial | 0 | |
| Razorscale | 7 | 7 partial | 3 | 3 wipe |
| XT-002 | 7 | 7 partial | 16 | 16 wipe |
| Assembly of Iron | 6 | 4 clean, 2 partial, under 3 different names | 31 | wipe, under 4 different names |
| Kologarn | 7 | 7 partial, 1 named "Right Arm" | 2 | named "Left Arm" / "Right Arm" |
| Auriaya | 7 | 2 clean, 3 partial, 1 wipe, 1 named "Sanctum Sentry" | 8 | 8 wipe |
| Freya | 6 | 6 wipe, 5 of them named "Elder Stonebark" | 42 | 36 named "Elder Stonebark", 6 "Freya" |
| Hodir | 8 | 7 wipe, 1 reset | 20 | 20 wipe |
| Mimiron | 9 | 9 wipe | 57 | 57 wipe |
| Thorim | 5 | 3 wipe, 2 reset | 49 | wipe / reset, 1 named "Sif" clean |
| General Vezax | 3 | 3 clean | 16 | 15 wipe, 1 reset |
| Yogg-Saron | 3 | 0 kills, split into about 10 encounters each | 58 | split, 8 pulls contain a "clean" piece, 5 "partial" |
| Algalon | 0 | | 29 | 27 clean, 1 partial, 1 wipe |
| Flame Leviathan | no markers | 3 clean, 5 partial (24 to 53 min long) | no markers | 12 wipe (up to 100 min), 3 reset |

Counts here pair each START only with the marker directly after it, so they are 2 kills lower
than the marker totals in "Verification".

Other stored boss encounters that match no server pull:
- "Freya" clean, 14 to 15 s, starting at the END marker of a real Freya kill (2 cases). Same for
  "Hodir" clean 15 s (2 cases).
- "Freya" partial 2055 s and "Hodir" partial 435 s / 866 s, also starting at a kill's END marker.
- "Algalon the Observer" reset, 1 to 2 s (27 cases), just before each real pull.
- "Ironwork Cannon" as a boss encounter (12 cases, Flame Leviathan gauntlet).
- 46 boss encounters longer than 15 minutes (Flame Leviathan 9, Hodir 9, Mimiron 7, XT-002 7,
  Elder Stonebark 5, others 9).
- 11 Yogg-Saron and 27 Algalon encounters of 3 s or less.

## Root causes

All in the path used for `azerothcore-mod` logs. Paths are relative to `combatlog/parser/`.

**R1. The server's verdict is read and thrown away.**
`azerothcore/parser.go:447-466` parses the END marker's `success`, and `:394-418` parses
`CHRONICLE_ENCOUNTER_CREDIT`. `common/instances/hookable.go:807-870` (`applyEncounterBoundary`,
`cutFight`) uses the markers only to cut the running fight. `Success`, `EncounterIndex` and
`EncounterCredit` have no reader. The result and the name are guessed from unit activity
instead (`hookable.go:977-1071`).

**R2. A creature that despawns alive is counted as killed.**
`azerothcore/parser.go:545-560` turns `CHRONICLE_UNIT_DESPAWN` into `messages.Slain`. The
module writes that line only for creatures that despawn while alive
(`ChronicleLogs_SC.cpp:574-582`).
- Algalon wipe: last player dies, `ENCOUNTER_END ...,0`, and 5 ms later Algalon despawns. The
  despawn falls inside the 500 ms grace after END (`hookable.go:799`), so the boss is "slain"
  and the fight is a clean kill.
- Yogg-Saron: when the fight resets early in phase 2, Yogg-Saron despawns 19 to 29 s after he
  entered combat. That piece is stored as a clean kill.

**R3. A boss that does not die makes the kill a wipe.**
Freya, Hodir, Thorim and Mimiron never produce `UNIT_DIED`. At the END marker the fight is cut
while the boss still has an open activity period. `Fight.EndStates`
(`common/encounter/encounter.go:110-129`) counts that as a timeout, and `BossRemains`
(`hookable.go:1386-1400`) stays true, so `hookable.go:1043-1048` returns wipe or reset.
Raw log, Freya kill: elders despawn, `ENCOUNTER_CREDIT ... "Freya"`, `ENCOUNTER_END 7,...,1`,
Freya despawns 15 s later.

**R4. The boss's leftover activity after the kill becomes a second fight.**
After the END cut the boss's period is still open, so a new fight starts at the cut and ends
when the boss despawns about 15 s later. Because of R2 that fight is a clean kill. This is the
15 s "Freya" and "Hodir" kill.

**R5. A unit can join a fight only once, and drops out after 60 s of silence.**
For server logs every creature is a `LogBased` character (`hookable.go:162-168`,
`wotlk/creatures/factories.go:10-21`). It starts only on `CHRONICLE_UNIT_COMBAT`
(`wotlk/creatures/logbased.go:33-37`), which the server writes once per combat entry, and its
period ends after 60 s without activity (`logbased.go:66-71`). Later damage cannot restart it
(`logbased.go:77-79`).
- Yogg-Saron enters combat once at the start of phase 2, is not attacked for minutes, times
  out, and is not part of the fight when he dies in phase 3. The adds' rule requires entry
  33288 to be slain (`wotlk/instances/raids.go:804-809`), so the kill is a wipe.
- Mimiron: Leviathan Mk II and VX-001 idle through later phases and time out. Both are
  required bosses (`raids.go:666-687`), so all 9 kills are wipes.
- Thorim stands on the balcony for minutes after entering combat. Same effect.

**R6. Nothing keeps the fight open between START and END.**
`hookable.go:777` closes the fight whenever no hostile is active. The only guard,
`ExplicitEncounterActive`, is set for Blizzard-format markers, not for the server's. With R5,
every gap between Yogg-Saron tentacle waves closes one encounter and opens another: 77 stored
encounters for 20 real pulls.

**R7. The START marker cuts off the first seconds of a pull.**
The server flips the boss state about 1.5 s after Algalon enters combat (14 s on the first pull
of a lockout). `applyEncounterBoundary` cuts at START, so that time becomes its own "reset"
encounter (`hookable.go:814-822`).

**R8. The fight is named after whichever named unit entered combat first.**
`hookable.go:995-1006` sorts hostiles by first activity, and `applyName` (`:1453-1463`) takes
the first one with a static `EncounterName`. The three elders are registered as standalone
bosses (`raids.go:623-625`) and Freya's script puts them in combat before her own combat line
(`boss_freya.cpp:499-561`), 1 to 9 ms earlier. Boss index 7 in the marker is ignored (R1).

**R9. A wipe has no end marker, so the fight can run for an hour.**
The module writes END only for boss state DONE or FAIL (`ChronicleLogs_SC.cpp:473-488`). The
normal wipe path goes back to NOT_STARTED (`BossAI::_Reset`, `_EnterEvadeMode`,
`ScriptedCreature.cpp:644-710`); in Ulduar only Algalon uses FAIL. Without an END, the fight
stays open as long as any registered hostile shows activity every 60 s, and the module logs
creature-versus-creature combat too (no player filter). Result: wipes of 15 to 100 minutes.

**R10. Adds still alive at the END marker turn a kill into "partial".**
Same mechanism as R3, for non-boss hostiles: their open period counts as a timeout, and
`hookable.go:1039-1042` returns partial. All Razorscale, XT-002 and Kologarn kills are stored
as partial.

**R11. Server unit info overwrites the boss table, and the table is shared.**
`azerothcore/encounters/consumer.go:68-84` copies affiliation and name from every
`CHRONICLE_UNIT_INFO` and ORs in the server's boss flag. Kologarn's arms, Sanctum Sentry, Feral
Defender and Sif become bosses, and Sara becomes friendly. `instances.FromMap`
(`common/instances/hostiles.go:56-60`) hands every Ulduar instance the same map, so the change
leaks into later parses and four parse workers write one Go map without a lock.

**R12. Flame Leviathan has no markers at all.**
Its script uses boss state SPECIAL instead of IN_PROGRESS (`boss_flame_leviathan.cpp:278`,
`:319-321`, `:645` in the AzerothCore tree), so the module writes neither START nor END. A kill
shows only as `CHRONICLE_ENCOUNTER_CREDIT ...,33113,...` plus `UNIT_DIED`. Without a START cut,
gauntlet trash, turrets ("Ironwork Cannon") and the boss merge into fights of up to 100
minutes.

**R13. Stored results are stale.** Three parser generations are mixed in the database (before
17 Sep, 17 Sep to 4 Oct, after 4 Oct). The differing Assembly of Iron names come from this.
Any fix needs a re-parse of the stored logs.

### What the server log offers as kill and wipe signals

- START is written on any change to boss state IN_PROGRESS. END,1 on IN_PROGRESS to DONE. END,0
  on IN_PROGRESS to FAIL. IN_PROGRESS to NOT_STARTED writes nothing
  (`mod-chronicle/src/ChronicleLogs_SC.cpp:467-490`).
- On a kill the order is CREDIT, END,1, then `UNIT_DIED` a few ms later (Hodir: END,1 then
  CREDIT). Freya, Hodir, Thorim, Mimiron and Algalon never write `UNIT_DIED`.
- CREDIT is written only for the first kill per lockout and never for Mimiron. It cannot be the
  only kill signal. It carries the encounter name ("Freya", "Hodir", "Yogg-Saron").
- A wipe without END shows as: boss `CHRONICLE_UNIT_EVADE` and/or `CHRONICLE_UNIT_DESPAWN`, or
  only as the next START of the same boss index (Yogg-Saron phase 1 wipes leave no other trace).
- `CHRONICLE_UNIT_DESPAWN` is written when the despawn is requested, even if it is delayed
  (Mimiron's machines: 7 s before they vanish; Algalon's timer: twice, 32 s apart).
- Same name, different unit: "Yogg-Saron" 33552 and keeper "Freya" 33410 appear during the
  Yogg-Saron fight. Match by entry from the GUID, never by name.
- The `CHRONICLE_UNIT_INFO` boss flag is `isWorldBoss() || IsDungeonBoss()`, so adds such as
  Kologarn's arms and Sanctum Sentry carry it.

### Which cause explains which reported symptom

| Symptom | Causes |
|---|---|
| Yogg-Saron kill shown as a wipe | R1, R5, R6 |
| Short pulls shown as kills | R2 (Yogg-Saron, Algalon), R4 (Freya, Hodir) |
| Algalon wipes shown as kills | R1, R2 |
| Freya shown as "Elder Stonebark" | R1, R8 |
