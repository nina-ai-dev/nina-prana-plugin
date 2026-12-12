package pmod

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type said struct{ Link, Why, Fix string }

// healthTold: every plugin_health it told her since last asked.
func healthTold(h *fake, from *int) (hs []said) {
	for _, t := range h.told[*from:] {
		if arg, ok := strings.CutPrefix(t, "plugin_health "); ok {
			var s said
			json.Unmarshal([]byte(arg), &s)
			hs = append(hs, s)
		}
	}
	*from = len(h.told)
	return
}

func want(t *testing.T, h *fake, from *int, what string, links ...string) []said {
	t.Helper()
	hs := healthTold(h, from)
	var got []string
	for _, s := range hs {
		got = append(got, s.Link)
	}
	if strings.Join(got, ",") != strings.Join(links, ",") {
		t.Fatalf("%s: told %v, want %v", what, got, links)
	}
	return hs
}

// reads: n rounds of reads, ten seconds apart, from at.
func reads(h *fake, p *Plugin, at *time.Time, n int) {
	for i := 0; i < n; i++ {
		*at = at.Add(every + time.Second)
		tick(h, p, *at)
	}
}

// Its only unit gone from the network is told as unreachable, the unit named with its room and address and what the
// person can do, once; when it answers again, well, once. CONTROLS: well is told once after its first read and not at
// every read; one or two reads without an answer tell nothing (the third does); still gone is not told again.
func TestAUnitNotFoundIsToldUnreachableAndBackWell(t *testing.T) {
	h, p, _, addr := started(t, "ADDR=living room")
	from, at := 0, t0
	want(t, h, &from, "CONTROL: before its first read its link is not known")
	tick(h, p, at)
	reads(h, p, &at, 1)
	want(t, h, &from, "its first read", "well")
	reads(h, p, &at, 3)
	want(t, h, &from, "CONTROL: well again at the next reads")

	p.units[0].host = "127.0.0.1:1" // gone from the network
	reads(h, p, &at, 2)
	want(t, h, &from, "CONTROL: two reads without an answer")
	reads(h, p, &at, 1)
	hs := want(t, h, &from, "three reads without an answer", "unreachable")
	if hs[0].Why != `its unit "Living Room 1" (living room, at 127.0.0.1:1) was not found on the network` || hs[0].Fix != fixUnit {
		t.Errorf("its words: %+v", hs[0])
	}
	reads(h, p, &at, 4)
	want(t, h, &from, "CONTROL: still gone")

	p.units[0].host = addr
	reads(h, p, &at, 1)
	want(t, h, &from, "it answers again", "well")
}

// With two units, one gone leaves its link well: her world would put every unit of an unwell plugin down, the one
// that works too (the gone one is unavailable by its own entities). Both gone is unreachable, both named; one back is
// well. CONTROL: the gone unit's entities are unavailable in her world all the while.
func TestOneOfTwoUnitsGoneLeavesItWell(t *testing.T) {
	h, p, _, addr := started(t, "ADDR=living room")
	other := httptest.NewServer(newUnit("Bedroom 2"))
	defer other.Close()
	p.units = append(p.units, &unit{host: strings.TrimPrefix(other.URL, "http://"), room: "bedroom"})
	from, at := 0, t0
	tick(h, p, at)
	reads(h, p, &at, 2)
	want(t, h, &from, "both read", "well")

	p.units[1].host = "127.0.0.1:1"
	reads(h, p, &at, 5)
	want(t, h, &from, "CONTROL: one of two gone")
	if !h.has("home_event", `"fan.prana_bedroom_2_supply_fan","state":"unavailable"`) {
		t.Errorf("CONTROL: the gone unit is not unavailable in her world: %v", h.told)
	}
	p.units[0].host = "127.0.0.1:2"
	reads(h, p, &at, 3)
	hs := want(t, h, &from, "both gone", "unreachable")
	if hs[0].Why != `none of its 2 units was found on the network: "Living Room 1" (living room, at 127.0.0.1:2), "Bedroom 2" (bedroom, at 127.0.0.1:1)` {
		t.Errorf("its words: %+v", hs[0])
	}
	p.units[0].host = addr
	reads(h, p, &at, 1)
	want(t, h, &from, "one back", "well")
}

// starting is a Nina that does not take its word yet (her home's plugin is started before her): refused, "tell again".
// With other set she is a Nina from before plugin_health; with older, one from before the link value unset (her
// main's words at 44a9279), who takes the other values.
type starting struct {
	*fake
	refuse int
	other  bool
	older  bool
	asked  []string // the link of every plugin_health she was asked to take
}

func (s *starting) Tell(action string, arg []byte) error {
	if action == "plugin_health" {
		var a said
		json.Unmarshal(arg, &a)
		s.asked = append(s.asked, a.Link)
		if s.older && a.Link == "unset" {
			return errors.New(`plugin_health: link "unset": well, unsigned, unreachable or refused`)
		}
		if s.refuse > 0 {
			s.refuse--
			if s.other {
				return errors.New("no action plugin_health")
			}
			return errors.New("plugin_health: she is not taking it yet (she is starting): tell again")
		}
	}
	return s.fake.Tell(action, arg)
}

// A unit that never answered since its start (no name of its own yet) is named by its room and address. A Nina who is
// starting refuses its word ("tell again"): told at its next ticks until she takes it, once. Taking its last unit
// out on its card leaves it not set up: unset (nothing of it is out of reach), in other words than never having had
// one.
func TestAUnitNeverFoundAndANinaStillStarting(t *testing.T) {
	f := newFake()
	f.env["NINA_PLUGIN_CONFIG"] = `{"units":"127.0.0.1:1=bedroom"}`
	h := &starting{fake: f, refuse: 3}
	p := &Plugin{H: h}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	from, at := 0, t0
	tick(f, p, at)
	reads(f, p, &at, 2)
	want(t, f, &from, "CONTROL: she took what she refused")
	if h.refuse != 2 {
		t.Fatalf("asked %d times before its third read", 3-h.refuse)
	}
	for i := 0; i < 3; i++ {
		at = at.Add(time.Second)
		tick(f, p, at)
	}
	hs := want(t, f, &from, "a unit never found", "unreachable")
	if hs[0].Why != "the bedroom unit (at 127.0.0.1:1) was not found on the network" {
		t.Errorf("its words: %+v", hs[0])
	}
	if code, _ := p.UI("POST", "/ui/remove", []byte(`{"host":"127.0.0.1:1"}`)); code != 200 {
		t.Fatal("remove")
	}
	hs = want(t, f, &from, "its last unit taken out", "unset")
	if hs[0].Why != "its last unit was taken out on her Settings" || hs[0].Fix != fixAdd {
		t.Errorf("its words: %+v", hs[0])
	}
	reads(f, p, &at, 3)
	want(t, f, &from, "CONTROL: unset told again")
}

// With no unit at all it is not set up: unset, told once at its first tick (no news to the person), with where to
// add one; its card's state says the same. A Nina who is starting is told when she takes it. The first unit added
// that answers makes it well. CONTROL: a unit known from its settings that never answers is unreachable, not unset
// (the test above).
func TestNoUnitIsUnsetAndTheFirstOneMakesItWell(t *testing.T) {
	g := newFake()
	h := &starting{fake: g, refuse: 2}
	q := &Plugin{H: h}
	q.Start()
	n, at := 0, t0
	tick(g, q, at)
	want(t, g, &n, "CONTROL: she took what she refused")
	reads(g, q, &at, 5)
	hs := want(t, g, &n, "no units", "unset")
	if hs[0].Why != "no ventilation unit added yet" || hs[0].Fix != fixAdd {
		t.Errorf("its words: %+v", hs[0])
	}
	q.tellCard()
	card := g.told[len(g.told)-1]
	if !strings.Contains(card, `"link":"unset"`) || !strings.Contains(card, `"link_why":"no ventilation unit added yet"`) {
		t.Errorf("its card's state with no unit: %s", card)
	}
	n = len(g.told)

	srv := httptest.NewServer(newUnit("Living Room 1"))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	if code, _ := q.UI("POST", "/ui/add", []byte(`{"host":"`+addr+`","room":"living room"}`)); code != 200 {
		t.Fatal("add")
	}
	reads(g, q, &at, 3)
	want(t, g, &n, "its first unit added and answering", "well")
	q.tellCard()
	if card := g.told[len(g.told)-1]; strings.Contains(card, `"link"`) {
		t.Errorf("CONTROL: its card's state with a unit names a link: %s", card)
	}
}

// A Nina from before the link value unset refuses it (400), and one from before plugin_health refuses the action:
// she is told nothing of a plugin not set up, asked once and not again, her log gets one line, and no other value
// is told in its place. CONTROL: another value refused by a Nina from before plugin_health (unreachable) is asked
// again a minute on, not at every tick.
func TestAnOlderNinaIsNotToldUnset(t *testing.T) {
	for _, old := range []*starting{
		{fake: newFake(), older: true},
		{fake: newFake(), refuse: 1 << 30, other: true},
	} {
		q := &Plugin{H: old}
		q.Start()
		at := t0
		for i := 0; i < 600; i++ { // ten minutes of her ticks
			at = at.Add(time.Second)
			tick(old.fake, q, at)
		}
		n, notTold := 0, 0
		for _, l := range old.fake.logged {
			if strings.HasPrefix(l, "not set up, and she does not take that word yet") {
				notTold++
			}
		}
		if strings.Join(old.asked, ",") != "unset" || notTold != 1 {
			t.Errorf("an older Nina (before plugin_health: %v) was asked %v in ten minutes, her log %q", old.other, old.asked, old.fake.logged)
		}
		if hs := healthTold(old.fake, &n); len(hs) != 0 {
			t.Errorf("an older Nina took %+v", hs)
		}
	}

	f := newFake()
	f.env["NINA_PLUGIN_CONFIG"] = `{"units":"127.0.0.1:1=bedroom"}`
	before := &starting{fake: f, refuse: 1 << 30, other: true}
	p := &Plugin{H: before}
	p.Start()
	at := t0
	tick(f, p, at)
	for i := 0; i < 5 && len(before.asked) == 0; i++ {
		reads(f, p, &at, 1)
	}
	if strings.Join(before.asked, ",") != "unreachable" {
		t.Fatalf("CONTROL: a Nina from before plugin_health was asked %v after its reads without an answer", before.asked)
	}
	for i := 0; i < 50; i++ {
		at = at.Add(time.Second)
		tick(f, p, at)
	}
	if strings.Join(before.asked, ",") != "unreachable" {
		t.Errorf("CONTROL: asked %v within 50 s", before.asked)
	}
	at = at.Add(15 * time.Second)
	tick(f, p, at)
	if strings.Join(before.asked, ",") != "unreachable,unreachable" {
		t.Errorf("CONTROL: a minute on she was asked %v", before.asked)
	}
}
