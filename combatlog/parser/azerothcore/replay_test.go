package azerothcore

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"text/tabwriter"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Emyrk/chronicle/combatlog/consumers"
	azencounters "github.com/Emyrk/chronicle/combatlog/parser/azerothcore/encounters"
	"github.com/Emyrk/chronicle/combatlog/parser/common/encounter"
	"github.com/Emyrk/chronicle/combatlog/parser/common/parsectx"
	"github.com/Emyrk/chronicle/combatlog/parser/common/registry"
	"github.com/Emyrk/chronicle/database"
)

const (
	replayLogDirEnv = "CHRONICLE_REPLAY_LOG_DIR"

	// how far before START a pull's fight may begin, the boss can be in
	// combat before the script flips its state
	replayPullLead = 20 * time.Second
	// another boss index starting this soon after a pull belongs to that pull
	replayPullJoin = 10 * time.Second
	// the kill has to land this close after the END line
	replayKillSlack = 600 * time.Millisecond
	replayMaxWipe   = 20 * time.Minute
)

// replayPull is one pull as the server reported it.
type replayPull struct {
	mapID uint32
	index uint32
	// zero when the log has a kill END with no START before it
	start time.Time
	// zero when the pull has no END line
	end time.Time
	// next marker after START, zero at end of log
	next time.Time
	kill bool
}

type replayEncounter struct {
	encounter.Encounter
	mapID uint32
}

// replaySummary counts pulls and problems per boss across all files.
type replaySummary struct {
	mu   sync.Mutex
	rows map[string]map[string]int
}

func (s *replaySummary) add(key string, columns ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rows == nil {
		s.rows = make(map[string]map[string]int)
	}
	if s.rows[key] == nil {
		s.rows[key] = make(map[string]int)
	}
	for _, column := range columns {
		s.rows[key][column]++
	}
}

var replayColumns = []string{"pulls", "kills", "ok", "missing", "split", "name", "result", "end", "long", "phantom"}

func (s *replaySummary) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	keys := make([]string, 0, len(s.rows))
	for key := range s.rows {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	rows := [][]string{append([]string{"boss"}, replayColumns...)}
	for _, key := range keys {
		row := []string{key}
		for _, column := range replayColumns {
			row = append(row, strconv.Itoa(s.rows[key][column]))
		}
		rows = append(rows, row)
	}
	return replayTable(rows)
}

// replayTable renders rows as an aligned text table.
func replayTable(rows [][]string) string {
	var buf bytes.Buffer
	w := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	for _, row := range rows {
		_, _ = fmt.Fprintln(w, strings.Join(row, "\t"))
	}
	_ = w.Flush()
	return buf.String()
}

func replayClock(at time.Time) string {
	if at.IsZero() {
		return "-"
	}
	return at.UTC().Format("15:04:05.000")
}

func replayPullTable(pulls []replayPull) string {
	rows := [][]string{{"start", "end", "next", "index", "kill"}}
	for _, pull := range pulls {
		rows = append(rows, []string{
			replayClock(pull.start), replayClock(pull.end), replayClock(pull.next),
			strconv.FormatUint(uint64(pull.index), 10), strconv.FormatBool(pull.kill),
		})
	}
	return replayTable(rows)
}

func replayEncounterTable(encounters []replayEncounter) string {
	rows := [][]string{{"start", "end", "name", "result", "boss", "from server"}}
	for _, enc := range encounters {
		rows = append(rows, []string{
			replayClock(enc.Combat.Start), replayClock(enc.Combat.End), enc.Name, string(enc.KillType),
			strconv.FormatBool(enc.Boss), strconv.FormatBool(enc.Combat.AuthoritativeSuccess != nil),
		})
	}
	return replayTable(rows)
}

// TestReplayServerLogs parses raw azerothcore-mod logs and checks that every
// pull the server reported became exactly one encounter with the server's
// result. Point CHRONICLE_REPLAY_LOG_DIR at a directory of raw log files.
func TestReplayServerLogs(t *testing.T) {
	dir := os.Getenv(replayLogDirEnv)
	if dir == "" {
		t.Skipf("%s is not set", replayLogDirEnv)
	}

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)

	summary := &replaySummary{}
	t.Cleanup(func() {
		t.Logf("replay summary\n%s", summary)
	})

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		t.Run(entry.Name(), func(t *testing.T) {
			t.Parallel()
			replayFile(t, path, summary)
		})
	}
}

func replayFile(t *testing.T, path string, summary *replaySummary) {
	t.Helper()

	pulls, err := readReplayLog(path, scanServerPulls)
	require.NoError(t, err)
	if len(pulls) == 0 {
		t.Skip("no encounter markers")
	}

	encounters, err := readReplayLog(path, parseReplayEncounters)
	require.NoError(t, err)

	report := [][]string{{"start", "index", "server", "got", "problem"}}

	// Latest pull first: a fight that began shortly before its START also
	// falls into the window of the pull before it, and belongs to the later one.
	matched := make(map[int]bool)
	claimed := make([][]int, len(pulls))
	for p := len(pulls) - 1; p >= 0; p-- {
		for i, enc := range encounters {
			if !matched[i] && pulls[p].matches(enc) {
				claimed[p] = append(claimed[p], i)
				matched[i] = true
			}
		}
	}

	failed := false
	for p, pull := range pulls {
		names := azencounters.ServerEncounterNames(pull.mapID)
		key := fmt.Sprintf("%d/%02d %s", pull.mapID, pull.index, names[pull.index])
		summary.add(key, "pulls")
		if pull.kill {
			summary.add(key, "kills")
		}

		got := claimed[p]
		problems := pull.check(encounters, got, names[pull.index])
		if len(problems) == 0 {
			summary.add(key, "ok")
			continue
		}
		summary.add(key, problems...)
		failed = true

		server := "wipe"
		if pull.kill {
			server = "kill"
		}
		described := make([]string, 0, len(got))
		for _, i := range got {
			enc := encounters[i]
			described = append(described, fmt.Sprintf("%s/%s/%s", enc.Name, enc.KillType, enc.Combat.End.Sub(enc.Combat.Start).Round(time.Second)))
		}
		at := pull.start
		if at.IsZero() {
			at = pull.end
		}
		report = append(report, []string{
			at.UTC().Format("01-02 15:04:05"), strconv.FormatUint(uint64(pull.index), 10), server,
			strings.Join(described, " "), strings.Join(problems, ","),
		})
	}

	// A boss fight outside every server pull, named like one of the map's
	// encounters. Flame Leviathan has no markers, so it's always outside.
	for i, enc := range encounters {
		if matched[i] || !enc.Boss || enc.Name == "Flame Leviathan" {
			continue
		}
		for index, name := range azencounters.ServerEncounterNames(enc.mapID) {
			if name != enc.Name {
				continue
			}
			summary.add(fmt.Sprintf("%d/%02d %s", enc.mapID, index, name), "phantom")
			failed = true
			report = append(report, []string{
				enc.Combat.Start.UTC().Format("01-02 15:04:05"), strconv.FormatUint(uint64(index), 10), "-",
				fmt.Sprintf("%s/%s/%s", enc.Name, enc.KillType, enc.Combat.End.Sub(enc.Combat.Start).Round(time.Second)),
				"phantom",
			})
		}
	}

	if failed {
		t.Errorf("server pulls and encounters disagree\n%s\nserver pulls\n%s\nencounters\n%s",
			replayTable(report), replayPullTable(pulls), replayEncounterTable(encounters))
	}
}

// matches reports whether an encounter belongs to this pull's time window.
func (p replayPull) matches(enc replayEncounter) bool {
	// only fights the parser closed with a server result are pull encounters
	if enc.Combat.AuthoritativeSuccess == nil {
		return false
	}
	if p.start.IsZero() {
		return !enc.Combat.Start.After(p.end) && enc.Combat.End.After(p.end.Add(-time.Second))
	}
	if enc.Combat.Start.Before(p.start.Add(-replayPullLead)) || enc.Combat.End.Before(p.start) {
		return false
	}
	return p.next.IsZero() || enc.Combat.Start.Before(p.next)
}

func (p replayPull) check(encounters []replayEncounter, got []int, wantName string) []string {
	if len(got) == 0 {
		return []string{"missing"}
	}
	if len(got) > 1 {
		return []string{"split"}
	}

	var problems []string
	enc := encounters[got[0]]
	if wantName != "" && enc.Name != wantName {
		problems = append(problems, "name")
	}

	if p.kill {
		if enc.KillType != encounter.KillTypeClean {
			problems = append(problems, "result")
		}
		if enc.Combat.End.Before(p.end.Add(-time.Millisecond)) || enc.Combat.End.After(p.end.Add(replayKillSlack)) {
			problems = append(problems, "end")
		}
		return problems
	}

	if enc.KillType != encounter.KillTypeWipe {
		problems = append(problems, "result")
	}
	if !p.next.IsZero() && enc.Combat.End.After(p.next) {
		problems = append(problems, "end")
	}
	if enc.Combat.End.Sub(enc.Combat.Start) > replayMaxWipe {
		problems = append(problems, "long")
	}
	return problems
}

// readReplayLog opens a stored raw log, gzip or plain, and hands it to read.
func readReplayLog[T any](path string, read func(io.Reader) (T, error)) (T, error) {
	var zero T

	f, err := os.Open(path)
	if err != nil {
		return zero, err
	}
	defer func() { _ = f.Close() }()

	buffered := bufio.NewReaderSize(f, 1<<20)
	magic, err := buffered.Peek(2)
	if err != nil {
		return zero, fmt.Errorf("peek %s: %w", path, err)
	}

	var r io.Reader = buffered
	if magic[0] == 0x1f && magic[1] == 0x8b {
		// appended segments are separate gzip members, the reader joins them
		gz, err := gzip.NewReader(buffered)
		if err != nil {
			return zero, fmt.Errorf("gunzip %s: %w", path, err)
		}
		defer func() { _ = gz.Close() }()
		r = gz
	}
	return read(r)
}

// scanServerPulls builds the pulls from the START and END lines alone.
func scanServerPulls(r io.Reader) ([]replayPull, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<26)

	var pulls []replayPull
	open := -1
	// boss indexes that started along with the latest pull, see serverPullJoin
	joined := make(map[uint32]bool)
	for sc.Scan() {
		line := sc.Text()
		cut := strings.Index(line, "  CHRONICLE_ENCOUNTER_")
		if cut < 0 {
			continue
		}
		ms, err := strconv.ParseInt(line[:cut], 10, 64)
		if err != nil {
			continue
		}
		at := time.UnixMilli(ms)

		fields := strings.Split(line[cut+2:], ",")
		if len(fields) < 3 {
			continue
		}
		index, errIndex := strconv.ParseUint(fields[1], 10, 32)
		mapID, errMap := strconv.ParseUint(fields[2], 10, 32)
		if errIndex != nil || errMap != nil {
			continue
		}

		switch fields[0] {
		case "CHRONICLE_ENCOUNTER_START":
			if open >= 0 && pulls[open].index != uint32(index) && at.Sub(pulls[open].start) <= replayPullJoin {
				joined[uint32(index)] = true
				continue
			}
			if open >= 0 {
				pulls[open].next = at
			}
			pulls = append(pulls, replayPull{mapID: uint32(mapID), index: uint32(index), start: at})
			open = len(pulls) - 1
			clear(joined)
		case "CHRONICLE_ENCOUNTER_END":
			if len(fields) < 5 {
				continue
			}
			kill := strings.TrimSpace(fields[4]) == "1"
			if open >= 0 && pulls[open].index == uint32(index) {
				pulls[open].end = at
				pulls[open].next = at
				pulls[open].kill = kill
				open = -1
				continue
			}
			if joined[uint32(index)] {
				delete(joined, uint32(index))
				continue
			}
			if kill {
				pulls = append(pulls, replayPull{mapID: uint32(mapID), index: uint32(index), end: at, next: at, kill: true})
			}
		}
	}
	return pulls, sc.Err()
}

// parseReplayEncounters runs the log through the same parser and consumer
// wiring the server uses for azerothcore-mod uploads.
func parseReplayEncounters(r io.Reader) ([]replayEncounter, error) {
	logger := slog.New(slog.DiscardHandler)
	ctx := parsectx.WithType(context.Background(), database.LogTypeAzerothcore)
	flavor, _ := parsectx.Flavor(ctx)

	p, err := New(ctx, logger, r, stubSpellDB{}, nil)
	if err != nil {
		return nil, err
	}

	output := azencounters.New(ctx, logger, registry.RegistryForFlavor(logger, flavor))
	c := consumers.New(logger, output)
	if err := c.ConsumeAll(ctx, p); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}

	var all []replayEncounter
	for _, inst := range output.Instances {
		finalized, err := inst.Finalize(ctx)
		if err != nil {
			return nil, fmt.Errorf("finalize %q: %w", inst.Name(), err)
		}
		for _, enc := range finalized.Encounters {
			all = append(all, replayEncounter{Encounter: enc, mapID: inst.CurrentZone.MapID})
		}
	}
	return all, nil
}
