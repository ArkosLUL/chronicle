package encounters

// serverEncounterNames gives the encounter name for the boss index an
// AzerothCore instance script reports, keyed by map id.
var serverEncounterNames = map[uint32]map[uint32]string{
	// Ulduar, UlduarBossIds in the instance script
	603: {
		0:  "Flame Leviathan",
		1:  "Ignis the Furnace Master",
		2:  "Razorscale",
		3:  "XT-002 Deconstructor",
		4:  "Assembly of Iron",
		5:  "Kologarn",
		6:  "Auriaya",
		7:  "Freya",
		8:  "Hodir",
		9:  "Mimiron",
		10: "Thorim",
		11: "General Vezax",
		12: "Yogg-Saron",
		13: "Algalon the Observer",
	},
	649: {
		0: "Northrend Beasts",
		1: "Lord Jaraxxus",
		2: "Faction Champions",
		3: "Twin Val'kyr",
		4: "Anub'arak",
	},
}

// markerlessBosses lists boss entries whose script never reports a pull, with
// their boss index, keyed by map id.
var markerlessBosses = map[uint32]map[uint32]uint32{
	// Flame Leviathan's boss state stays "special" across wipes
	603: {33113: 0, 34003: 0},
}

// ServerEncounterNames returns the boss index to encounter name table for a
// map, or nil when the map has none.
func ServerEncounterNames(mapID uint32) map[uint32]string {
	return serverEncounterNames[mapID]
}
