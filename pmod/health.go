package pmod

import (
	"strconv"
	"strings"
	"time"
)

// Its own self-check (nina-live wasmplug/ABI.md tell("plugin_health"), docs/design/plugin-health.md; the user,
// 2026-12-11: "if … a source is not present, this should be relayed: the person, the director, everybody knows the
// state of the plugin"). It has no account: its link is its units on the person's network.
//
//   - well: a unit answered its last read;
//   - unset: it has no unit: none added yet, or the last one taken out on its card. Not set up: nothing failed, no
//     news to the person, her world's line "not set up yet" (nina-controller, 2026-12-12: "No unit ever added or
//     found = unset"; nina-live core/pluginhealth.go);
//   - unreachable: none of its units is found on the network, each named with its room and address. A unit is not
//     found after three reads in a row without an answer (half a minute: a unit's Wi-Fi drops a read now and then).
//
// One unit of several not answering leaves its link well: her world would put every unit of an unwell plugin down,
// the ones that work too. That unit's own absence is its entities' state ("unavailable", as before).
// Nina is told when its link changes, and once after its start when it is known (with no units, at its first tick).
type health struct{ link, why, fix string }

const (
	lostAfter = 3 // reads in a row without an answer: the unit is not on the network
	fixUnit   = "check that the unit has power and is on the Wi-Fi; if its address changed, give the new one on her Settings, Ventilation"
	fixAdd    = "add a unit by its address on her Settings, Ventilation"
)

// name is a unit in the person's words: "Living Room 1" (living room, at 192.168.1.128); one that never said its
// name: the bedroom unit (at 192.168.1.130).
func (u *unit) name() string {
	s := ""
	if u.label != "" && u.label != u.host {
		s = strconv.Quote(u.label) + " ("
		if u.room != "" {
			s += u.room + ", "
		}
		return s + "at " + u.host + ")"
	}
	if u.room != "" {
		return "the " + u.room + " unit (at " + u.host + ")"
	}
	return "the unit at " + u.host
}

// judge: its link from its units as last read.
func (p *Plugin) judge() {
	var lost []string
	units, answering := 0, false
	for _, u := range p.units {
		if u.adding { // asked on its card just now: not one of its units yet
			continue
		}
		units++
		switch {
		case u.misses == 0 && !u.read.IsZero():
			answering = true
		case u.misses >= lostAfter:
			lost = append(lost, u.name())
		}
	}
	switch {
	case answering:
		p.link = health{link: "well"}
	case units > 0 && len(lost) == units:
		why := lost[0] + " was not found on the network"
		if strings.HasPrefix(why, `"`) {
			why = "its unit " + why
		}
		if units > 1 {
			why = "none of its " + strconv.Itoa(units) + " units was found on the network: " + strings.Join(lost, ", ")
		}
		p.link = health{"unreachable", why, fixUnit}
	case units == 0 && p.link.link != "unset":
		why := "no ventilation unit added yet"
		if p.link.link != "" { // it had units: the last one taken out on its card. Nothing of it is out of reach
			why = "its last unit was taken out on her Settings"
		}
		p.link = health{"unset", why, fixAdd}
	}
	p.tellHealth()
}

// tellHealth tells Nina its link when it is not what she was last told. A call before she runs (her home's plugin is
// started before her) is refused with "tell again": asked at the next tick. Any other refusal (a Nina from before
// plugin_health) is logged once and asked again a minute on; of unset, not asked again at all (unsetRefused).
func (p *Plugin) tellHealth() {
	if p.link.link == "" || p.link == p.toldLink || p.now.Before(p.tellAfter) || p.link.link == "unset" && p.unsetRefused {
		return
	}
	// still unreachable is not news: its words change when a unit's address is changed or a gone unit's read comes in
	// before the one that answers again, and she would be told unreachable twice in a row
	if p.link.link == "unreachable" && p.toldLink.link == "unreachable" {
		return
	}
	b := field(field(field(append(evBuf[:0], '{'), "link", p.link.link), "why", p.link.why), "fix", p.link.fix)
	if err := p.H.Tell("plugin_health", append(b, '}')); err != nil {
		if strings.Contains(err.Error(), "tell again") {
			return
		}
		if p.link.link == "unset" {
			// a Nina from before the value (she answers: link "unset": well, unsigned, unreachable or refused), or
			// from before plugin_health: she is told nothing of it, as before this plugin told its state, and never
			// another value in its place (nothing failed). She is the same Nina until this module starts again
			// with her: not asked again.
			p.unsetRefused = true
			p.H.Log("not set up, and she does not take that word yet (an older Nina): not told (" + err.Error() + ")")
			return
		}
		if p.tellAfter.IsZero() {
			p.H.Log("its state not told (" + p.link.link + "): " + err.Error())
		}
		p.tellAfter = p.now.Add(time.Minute)
		return
	}
	p.toldLink, p.tellAfter = p.link, time.Time{}
}
