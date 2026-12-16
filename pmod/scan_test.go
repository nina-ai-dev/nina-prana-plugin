package pmod

import (
	"strings"
	"testing"
	"time"
)

// Scan on its card: Nina's look starts; its tick asks what the look found while it goes on; the card hears the units
// found (their address and label), a unit here already told as such, and one found is added by its address.
func TestItsCardLooksForUnitsAndAddsOneFound(t *testing.T) {
	h, p, _, addr := started(t, "ADDR=living room")
	h.machine = map[string]string{
		"scan _prana._tcp":    `{"type":"_prana._tcp","scanning":true,"found":[]}`,
		"scanned _prana._tcp": `{"type":"_prana._tcp","scanning":false,"found":[{"name":"A0A3B3957B58","address":"127.0.0.1:2","port":12345,"txt":{"label":"badriom          ","maxSpeed":"60"}},{"name":"E465B8868CE0","address":"` + addr + `","txt":{"label":"lab"}}]}`,
	}
	tick(h, p, t0)
	if code, _ := p.UI("POST", "/ui/scan", []byte(`{}`)); code != 200 || !h.has("plugin_event", `"scanning":true`) || !h.has("plugin_event", "looking for Prana units") {
		t.Fatalf("scan: %d, %v", code, h.told[len(h.told)-1])
	}
	tick(h, p, t0.Add(500*time.Millisecond)) // under a second: not asked again
	if n := strings.Count(strings.Join(h.asked, "|"), "scanned"); n != 0 {
		t.Fatalf("asked %d times within a second: %v", n, h.asked)
	}
	tick(h, p, t0.Add(1500*time.Millisecond))
	last := h.told[len(h.told)-1]
	if !strings.Contains(last, `"found":[{"host":"127.0.0.1:2","label":"badriom","name":"A0A3B3957B58"}`) || !strings.Contains(last, `"scanning":false`) ||
		!strings.Contains(last, "found one new unit") {
		t.Fatalf("what it found, to its card: %v", last)
	}
	tick(h, p, t0.Add(3*time.Second)) // its look ended: not asked again
	if n := strings.Count(strings.Join(h.asked, "|"), "scanned"); n != 1 {
		t.Fatalf("asked after the look ended: %v", h.asked)
	}
	if code, _ := p.UI("POST", "/ui/add", []byte(`{"host":"127.0.0.1:2","room":"bedroom"}`)); code != 200 || len(p.units) != 2 {
		t.Fatalf("the unit found, added: %d, %d units", code, len(p.units))
	}
}

// A Nina without the look refuses it: its card says so and keeps adding by address.
func TestItsCardOnANinaThatCannotLook(t *testing.T) {
	h, p, _, _ := started(t, "ADDR=living room")
	tick(h, p, t0)
	if code, _ := p.UI("POST", "/ui/scan", []byte(`{}`)); code != 200 || p.scanning || !h.has("plugin_event", "cannot look for units") ||
		!h.has("plugin_event", "add one by its address") {
		t.Fatalf("refused: %v", h.told[len(h.told)-1])
	}
}
