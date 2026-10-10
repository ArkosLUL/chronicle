package instances

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Emyrk/chronicle/combatlog/parser/common/characters/period"
	"github.com/Emyrk/chronicle/combatlog/parser/common/messages"
	"github.com/Emyrk/chronicle/combatlog/parser/guid"
	"github.com/Emyrk/chronicle/combatlog/parser/types"
)

// encounterEndGrace is how long a closing boundary waits for the kill to finish
// landing in the log.
//
// AzerothCore reports the end of an encounter when it grants kill credit, which
// precedes the boss's UNIT_DIED by a few tens of milliseconds. Cutting on the
// boundary itself put the death in the following fight, so the boss encounter
// recorded no kill at all.
const encounterEndGrace = 500 * time.Millisecond

const (
	// serverPullIdle ends a pull that never gets an END line. Most scripts
	// report a wipe by going back to "not started", which older logs don't
	// carry, so no fighting between the raid and its enemies for this long
	// has to stand in for it.
	serverPullIdle = 60 * time.Second

	// serverPullLead is how long before START the boss may already be in
	// combat and still belong to the pull. Some scripts flip the boss state
	// late (Algalon: 1.5s, 14s on the first pull of a lockout).
	serverPullLead = 20 * time.Second

	// serverPullJoin is how long after a pull's START another boss index may
	// start and still be the same fight. Sartharion's drakes have boss states
	// of their own and go in progress with him.
	serverPullJoin = 10 * time.Second
)

// serverPull is a boss pull the server reported as started and that has not
// ended yet. While one is open the fight is held open, see openServerPull.
type serverPull struct {
	index  uint32
	opened messages.Message

	// lastCombat is the last damage between the raid and a hostile unit. A
	// failed pull ends here no matter what told us it was over, so a late END
	// line and a missing one give the same encounter.
	lastCombat messages.Message

	// synthetic pulls were opened from a marker-less boss's own combat lines
	synthetic bool

	// joined holds the other boss indexes that started along with this pull.
	// Their END lines say nothing about the fight, it ends with this pull.
	joined map[uint32]struct{}
}

// closedServerPull points at the encounter of the last pull that was closed
// without an END line, in case its END still shows up.
type closedServerPull struct {
	index uint32
	fight int
}

// SetServerEncounterNames installs the encounter names for the boss indexes
// the server reports. An index without a name keeps the inferred one.
func (h *Hookable) SetServerEncounterNames(names map[uint32]string) {
	h.serverEncounterNames = names
}

// SetMarkerlessBosses lists boss entries, with their boss index, whose script
// never reports a pull. Their own combat enter and death lines stand in for
// the START and END lines.
func (h *Hookable) SetMarkerlessBosses(bosses map[uint32]uint32) {
	h.markerlessBosses = maps.Clone(bosses)
}

// applyEncounterBoundary handles a START or END line written by the server.
func (h *Hookable) applyEncounterBoundary(msg *messages.ChronicleEncounterBoundary) error {
	if !msg.Start {
		return h.endServerPull(msg)
	}

	// the script does report this boss after all, stop guessing its pulls
	if h.dropMarkerless(msg.EncounterIndex) {
		if pull := h.serverPull; pull != nil && pull.synthetic && pull.index == msg.EncounterIndex {
			pull.synthetic = false
			return nil
		}
	}
	return h.openServerPull(msg, false)
}

// openServerPull starts a pull. From here to its close the fight stays open:
// it does not end when no hostile is active, and units do not time out.
func (h *Hookable) openServerPull(start *messages.ChronicleEncounterBoundary, synthetic bool) error {
	// a kill still waiting out its grace ends before the next pull begins
	if h.pendingClose != nil {
		if err := h.closeServerPull(true, h.pendingClose); err != nil {
			return err
		}
	}

	// only between boss states the script itself reported
	if pull := h.serverPull; pull != nil && !pull.synthetic && !synthetic {
		if pull.index != start.EncounterIndex && start.Date().Sub(pull.opened.Date()) <= serverPullJoin {
			if pull.joined == nil {
				pull.joined = make(map[uint32]struct{})
			}
			pull.joined[start.EncounterIndex] = struct{}{}
			return nil
		}
	}

	h.closedPull = nil
	if h.serverPull != nil {
		if err := h.failServerPull(start); err != nil {
			return err
		}
	}

	if !h.pullAdoptsActiveFight(start) {
		// Trash that was already being fought becomes its own fight. Units
		// still in combat carry over into the pull, clipped by the floor.
		at := &period.Moment{Timestamp: start, Reason: "server-reported encounter start"}
		if err := h.cutFight(start, at); err != nil {
			return err
		}
	}

	h.serverPull = &serverPull{index: start.EncounterIndex, opened: start, synthetic: synthetic}
	h.Characters.SetExplicitEncounterActive(true)
	return nil
}

// pullAdoptsActiveFight reports whether the fight already running at START is
// the start of this pull: it is young and the boss is already in it.
func (h *Hookable) pullAdoptsActiveFight(start messages.Message) bool {
	if !h.currentFight.active() {
		return false
	}
	if start.Date().Sub(h.currentFight.Start.Timestamp.Date()) > serverPullLead {
		return false
	}
	for id := range h.currentFight.ActiveHostiles {
		char, ok := h.Characters.Get(id)
		if ok && char.IsActive() && h.IdentifyUnit(id).Boss {
			return true
		}
	}
	return false
}

// endServerPull handles an END line.
func (h *Hookable) endServerPull(msg *messages.ChronicleEncounterBoundary) error {
	pull := h.serverPull
	if pull != nil && pull.index == msg.EncounterIndex {
		if h.pendingClose != nil {
			return nil
		}
		if !msg.Success {
			return h.closeServerPull(false, msg)
		}
		h.pendingClose = msg
		h.pendingCloseAt = msg.Date().Add(encounterEndGrace)
		return nil
	}

	if pull != nil {
		if _, joined := pull.joined[msg.EncounterIndex]; joined {
			delete(pull.joined, msg.EncounterIndex)
			return nil
		}
	}

	// An END for a pull that is not open. A failed one has nothing left to
	// say: the pull was already closed as a wipe.
	if !msg.Success {
		return nil
	}

	// The pull was closed as a wipe, by silence or by another boss being
	// pulled on top of it, but the server says it was a kill.
	if closed := h.closedPull; closed != nil && closed.index == msg.EncounterIndex {
		killed := true
		h.completedFights[closed.fight].AuthoritativeSuccess = &killed
		h.closedPull = nil
		return nil
	}

	// the START never made it into the log, the fight in progress is the kill
	if pull == nil && h.currentFight.active() {
		h.serverPull = &serverPull{index: msg.EncounterIndex, opened: msg}
		h.Characters.SetExplicitEncounterActive(true)
		h.pendingClose = msg
		h.pendingCloseAt = msg.Date().Add(encounterEndGrace)
	}
	return nil
}

// settlePendingClose closes a killed pull once the grace after its END line
// has elapsed.
func (h *Hookable) settlePendingClose(m messages.Message) error {
	if h.pendingClose == nil || !m.Date().After(h.pendingCloseAt) {
		return nil
	}
	return h.closeServerPull(true, h.pendingClose)
}

// trackServerPull remembers the pull's last raid combat and closes the pull as
// a wipe once that is too long ago.
func (h *Hookable) trackServerPull(m messages.Message) error {
	pull := h.serverPull
	if pull == nil || h.pendingClose != nil {
		return nil
	}
	// boundaries close the pull themselves and carry more than silence does
	if _, ok := m.(*messages.ChronicleEncounterBoundary); ok {
		return nil
	}

	last := pull.opened
	if pull.lastCombat != nil {
		last = pull.lastCombat
	}
	if m.Date().Sub(last.Date()) > serverPullIdle {
		return h.failServerPull(m)
	}

	if h.isRaidCombat(m) {
		pull.lastCombat = m
	}
	return nil
}

// trackMarkerlessBoss turns the combat enter and death of a boss without
// server markers into the START and END of its pull.
func (h *Hookable) trackMarkerlessBoss(m messages.Message) error {
	if len(h.markerlessBosses) == 0 {
		return nil
	}

	switch msg := m.(type) {
	case *messages.UnitCombatEnter:
		index, ok := h.markerlessIndex(msg.UnitGUID)
		if !ok {
			return nil
		}
		if char, exists := h.Characters.Get(msg.UnitGUID); exists && char.IsActive() {
			return nil
		}
		return h.openServerPull(&messages.ChronicleEncounterBoundary{
			MessageBase:    messages.Base(m.Date(), messages.WithSynthetic()),
			Start:          true,
			EncounterIndex: index,
		}, true)
	case *messages.Slain:
		index, ok := h.markerlessIndex(msg.Victim)
		if !ok || h.serverPull == nil || h.serverPull.index != index {
			return nil
		}
		return h.endServerPull(&messages.ChronicleEncounterBoundary{
			MessageBase:    messages.Base(m.Date(), messages.WithSynthetic()),
			EncounterIndex: index,
			Success:        true,
		})
	}
	return nil
}

func (h *Hookable) markerlessIndex(id guid.GUID) (uint32, bool) {
	if id.IsPlayer() || id.IsPet() {
		return 0, false
	}
	entry, ok := id.GetEntry()
	if !ok {
		return 0, false
	}
	index, ok := h.markerlessBosses[entry]
	return index, ok
}

func (h *Hookable) dropMarkerless(index uint32) bool {
	dropped := false
	for entry, i := range h.markerlessBosses {
		if i == index {
			delete(h.markerlessBosses, entry)
			dropped = true
		}
	}
	return dropped
}

// failServerPull closes the open pull as a wipe when nothing in the log said
// so, and remembers it in case an END line still arrives.
func (h *Hookable) failServerPull(trigger messages.Message) error {
	index := h.serverPull.index
	hadFight := h.currentFight.active()
	if err := h.closeServerPull(false, trigger); err != nil {
		return err
	}
	if hadFight {
		h.closedPull = &closedServerPull{index: index, fight: len(h.completedFights) - 1}
	}
	return nil
}

// closeServerPull ends the open pull with the server's result and closes its
// fight, if it has one.
func (h *Hookable) closeServerPull(success bool, trigger messages.Message) error {
	pull := h.serverPull
	boundary := h.pendingClose
	h.serverPull = nil
	h.pendingClose = nil
	h.Characters.SetExplicitEncounterActive(false)

	if !h.currentFight.active() {
		// nobody fought, drop the empty shell
		h.currentFight = nil
		return nil
	}

	end := h.failedPullEnd(pull)
	if success {
		// Events that trail the END line, a boss dying just after kill
		// credit, stay inside the fight.
		end = &period.Moment{Timestamp: boundary, Reason: "server-reported encounter end"}
		if h.lastMessage != nil && h.lastMessage.Date().After(boundary.Date()) {
			end = &period.Moment{Timestamp: h.lastMessage, Reason: "last event after server-reported encounter end"}
		}
	}

	if name, ok := h.serverEncounterNames[pull.index]; ok {
		h.currentFight.AuthoritativeName = name
	}
	h.currentFight.AuthoritativeSuccess = &success

	h.endPullHostiles(success, end)
	return h.cutFight(trigger, end)
}

// failedPullEnd is where a failed pull ends: its last raid combat, or the
// fight's own start when there was none.
func (h *Hookable) failedPullEnd(pull *serverPull) *period.Moment {
	start := h.currentFight.Start
	if pull.lastCombat == nil || pull.lastCombat.Date().Before(start.Timestamp.Date()) {
		return start
	}
	return &period.Moment{Timestamp: pull.lastCombat, Reason: "last raid combat of a failed pull"}
}

// endPullHostiles ends every hostile of the fight that is still active, so
// none of them opens a new fight after the pull.
//
// A boss that yields instead of dying is still in combat at a kill and only
// despawns seconds later. Left alone it started a second fight that ended as
// a kill of its own.
func (h *Hookable) endPullHostiles(success bool, end *period.Moment) {
	var slain, reset []guid.GUID
	for id := range h.currentFight.ActiveHostiles {
		char, ok := h.Characters.Get(id)
		if !ok || !char.IsActive() {
			continue
		}
		// started after the pull ended, it belongs to whatever comes next
		cur, ok := char.CurrentPeriod()
		if !ok || cur.Start == nil || cur.Start.Timestamp.Date().After(end.Timestamp.Date()) {
			continue
		}

		identity := h.IdentifyUnit(id)
		if success && identity.Boss && identity.EncounterName != "" {
			slain = append(slain, id)
			continue
		}
		reset = append(reset, id)
	}
	slices.Sort(slain)
	slices.Sort(reset)

	h.Characters.EndActive(end.Timestamp, "server encounter end", period.EndStateSlain, slain...)
	h.Characters.EndActive(end.Timestamp, "server encounter end", period.EndStateReset, reset...)
}

// cutFight closes the fight in progress at end and makes end the floor for the
// next fight.
func (h *Hookable) cutFight(trigger messages.Message, end *period.Moment) error {
	if h.currentFight.active() {
		for _, hook := range h.hooks {
			hook.FightEnded(h.currentFight.EncounterID, trigger)
		}
		h.currentFight.End = end
		if err := h.finalizeFight(); err != nil {
			return fmt.Errorf("closing fight at boundary: %w", err)
		}
	} else {
		// Nothing to close, but drop the empty shell so the next fight picks up
		// the new floor.
		h.currentFight = nil
	}

	h.fightFloor = end
	return nil
}

// isRaidCombat reports whether m is damage between the raid and a hostile
// unit. The server also logs creatures fighting each other, which must not
// keep a wiped pull alive.
func (h *Hookable) isRaidCombat(m messages.Message) bool {
	dmg, ok := m.(*messages.Damage)
	if !ok || dmg.Caster == nil || dmg.HitType.Has(types.HitTypeEvade) {
		return false
	}
	return h.canBattle(*dmg.Caster) != h.canBattle(dmg.Target)
}

// canBattle is IdentifyUnit(id).CanBattle() without counting the unit as an
// unknown one.
func (h *Hookable) canBattle(id guid.GUID) bool {
	if id.IsPlayer() || id.IsPet() {
		return false
	}
	entry, ok := id.GetEntry()
	if !ok {
		return false
	}
	return h.HostileEntries()[entry].CanBattle()
}
