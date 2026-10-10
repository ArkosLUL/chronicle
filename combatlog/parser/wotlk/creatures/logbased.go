package creatures

import (
	"time"

	"github.com/Emyrk/chronicle/combatlog/parser/common/characters"
	"github.com/Emyrk/chronicle/combatlog/parser/common/characters/period"
	"github.com/Emyrk/chronicle/combatlog/parser/guid"
	"github.com/Emyrk/chronicle/combatlog/parser/common/messages"
)

type LogBased struct {
	*characters.Base[*period.InactivityPeriod]
	*Unstartable
}

func NewLogBasedCharacter(id guid.GUID, all *characters.Characters) *LogBased {
	c := &LogBased{
		Base: characters.NewBaseCharacter[*period.InactivityPeriod](id, all),
	}
	c.Unstartable = &Unstartable{CharacterBase: c}
	return c
}

func (c *LogBased) Process(m messages.Message) error {
	// Timeouts should be checked on every timestamp. Not inside a server
	// reported pull: combat enter is logged once, so a boss that idles for a
	// phase could never rejoin its own fight.
	cur, ok := c.Activity.Current()
	if ok && !c.Lookup().ExplicitEncounterActive() {
		cur.HandleTimeout(m.Date())
	}

	switch msg := m.(type) {
	case *messages.UnitCombatEnter:
		if msg.UnitGUID == c.ID() {
			c.Start("combat enter", m)
		}
		return nil
	case *messages.UnitEvade:
		if msg.UnitGUID == c.ID() {
			c.End("evade", m, period.EndStateReset)
		}
		return nil
	case *messages.UnitDespawn:
		if msg.UnitGUID == c.ID() {
			c.End("despawn", m, period.EndStateReset)
			return nil
		}
		owner, ok := c.Owner()
		if ok && owner == msg.UnitGUID {
			c.End("owner despawn", m, period.EndStateReset)
		}
		return nil
	case *messages.EncounterCredit:
		// bosses that yield instead of dying only ever get the credit line
		if msg.UnitGUID == c.ID() && !c.ID().IsPlayer() {
			c.Died("encounter credit", m)
		}
		return nil
	case *messages.Slain:
		if c.ID() == msg.Victim {
			c.Died(characters.ReasonSlain, m)
			return nil
		}

		// Pets are tied to their owners.
		owner, ok := c.Owner()
		if ok && owner == msg.Victim {
			c.Died(characters.ReasonOwnerSlain, m)
			return nil
		}
	}

	// We want combat start to be server side defined. So only bumping should work.
	err := characters.ProcessCommonActivity(c.Unstartable, m)
	if err != nil {
		return err
	}

	return nil
}

func (c *LogBased) Start(reason string, m messages.Message) {
	c.Activity.Start(
		period.NewInactivityPeriod(c.ID(), time.Minute),
		reason, m,
	)
}

type Unstartable struct {
	characters.CharacterBase
}

func (c *Unstartable) Start(reason string, m messages.Message) {
	c.Bump(reason, m)
}
