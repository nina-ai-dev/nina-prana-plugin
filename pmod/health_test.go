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
type starting struct {
	*fake
	refuse int
}

func (s *starting) Tell(action string, arg []byte) error {
	if action == "plugin_health" && s.refuse > 0 {
		s.refuse--
		return errors.New("plugin_health: she is not taking it yet (she is starting): tell again")
	}
	return s.fake.Tell(action, arg)
}

// A unit that never answered since its start (no name of its own yet) is named by its room and address. A Nina who is
// starting refuses its word ("tell again"): told at its next ticks until she takes it, once. Taking its last unit
// out on its card leaves nothing out of reach: well. CONTROL: with no units at all it says nothing.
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
	want(t, f, &from, "its last unit taken out", "well")

	g := newFake()
	q := &Plugin{H: g}
	q.Start()
	n, at2 := 0, t0
	reads(g, q, &at2, 5)
	want(t, g, &n, "CONTROL: no units")
}
