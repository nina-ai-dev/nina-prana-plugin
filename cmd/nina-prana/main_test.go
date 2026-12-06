package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeUnit answers as a Prana unit does (its local API): its state changes with the commands it gets.
type fakeUnit struct {
	mu    sync.Mutex
	label string
	state map[string]any
	got   []string
}

func (f *fakeUnit) serve(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /info":
			json.NewEncoder(w).Encode(map[string]any{"manufactureId": "A0", "fwVersion": 49, "pranaModel": 2, "label": f.label + "      "})
		case "GET /getState":
			json.NewEncoder(w).Encode(f.state)
		case "POST /setSpeedIsOn", "POST /setSwitch":
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			bb, _ := json.Marshal(b)
			f.got = append(f.got, r.URL.Path+" "+string(bb))
			if r.URL.Path == "/setSpeedIsOn" {
				fan := f.state[b["fanType"].(string)].(map[string]any)
				fan["is_on"] = b["value"]
			} else {
				f.state[b["switchType"].(string)] = b["value"]
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func newFake(label string) *fakeUnit {
	fan := func(on bool) map[string]any { return map[string]any{"speed": 2, "is_on": on, "max_speed": 60} }
	return &fakeUnit{label: label, state: map[string]any{"supply": fan(false), "extract": fan(false), "bounded": fan(false),
		"bound": false, "night": false, "boost": false, "heater": false, "winter": false, "outside_temperature": 69}}
}

// fakeNina keeps what the plugin posts to her panel.
func fakeNina(t *testing.T) (*Nina, func() []string) {
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Action, Arg string }
		json.NewDecoder(r.Body).Decode(&b)
		mu.Lock()
		got = append(got, b.Action+" "+b.Arg)
		mu.Unlock()
		w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return &Nina{URL: srv.URL, Token: "tok"}, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), got...) }
}

// Its units for her home's map, each with its room and its prefix from its label (the user, 2026-12-06: the Prana
// units on the local Wi-Fi, no account). CONTROL: a unit that does not answer is not brought, and said.
func TestItsUnitsJoinHerHome(t *testing.T) {
	bed, lab := newFake("badriom"), newFake("lab")
	p := &Plugin{Units: parseUnits(bed.serve(t) + "=bedroom, " + lab.serve(t) + "=living room; 127.0.0.1:1=attic")}
	d := p.discover(context.Background(), `{"rooms":{"r1":{"name":"bedroom"},"r2":{"name":"living room"}}}`)
	b, _ := json.Marshal(d)
	for _, want := range []string{`{"kind":"unit","name":"badriom","prefix":"prana_badriom","room":"bedroom"}`,
		`{"kind":"unit","name":"lab","prefix":"prana_lab","room":"living room"}`, `"summary":"2 of 3 Prana units answer"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("discover lacks %s: %s", want, b)
		}
	}
}

// Her rules' commands to a unit become its own calls (on and off both fans; boost and night a switch with the other
// off; normal both off; heater a switch), and its state goes to her world under the entities her world reads for a
// unit, the preset as preset_mode. CONTROL: a command for a prefix it does not have is refused, nothing sent.
func TestHerRulesCommandsReachTheUnit(t *testing.T) {
	bed := newFake("badriom")
	nina, posted := fakeNina(t)
	p := &Plugin{Units: parseUnits(bed.serve(t) + "=bedroom"), Nina: nina}
	ctx := context.Background()
	p.discover(ctx, "")
	for _, c := range []map[string]any{
		{"kind": "unit", "role": "u1", "op": "on", "entity": "prana_badriom"},
		{"kind": "unit", "role": "u1", "op": "preset", "value": "boost", "entity": "prana_badriom"},
		{"kind": "unit", "role": "u1", "op": "heater", "value": true, "entity": "prana_badriom"},
	} {
		if ok, err := p.do(ctx, c); !ok || err != nil {
			t.Fatalf("%v: %v %v", c, ok, err)
		}
	}
	got := strings.Join(bed.got, "\n")
	for _, want := range []string{`/setSpeedIsOn {"fanType":"supply","value":true}`, `/setSpeedIsOn {"fanType":"extract","value":true}`,
		`/setSwitch {"switchType":"night","value":false}`, `/setSwitch {"switchType":"boost","value":true}`,
		`/setSwitch {"switchType":"heater","value":true}`} {
		if !strings.Contains(got, want) {
			t.Errorf("the unit lacks %s:\n%s", want, got)
		}
	}
	p.poll(ctx, true)
	ev := strings.Join(posted(), "\n")
	for _, want := range []string{`"entity_id":"fan.prana_badriom_supply_fan"`, `"preset_mode":"boost"`, `"state":"on"`,
		`"entity_id":"switch.prana_badriom_heater"`, `"entity_id":"sensor.prana_badriom_outside_temperature"`, `"state":"6.9"`, `"token":"tok"`} {
		if !strings.Contains(ev, want) {
			t.Errorf("her world lacks %s:\n%s", want, ev)
		}
	}
	n := len(bed.got)
	if ok, _ := p.do(ctx, map[string]any{"kind": "unit", "op": "on", "entity": "prana_nobody"}); ok || len(bed.got) != n {
		t.Error("CONTROL: a unit it does not have was commanded")
	}
}

func TestParseUnits(t *testing.T) {
	us := parseUnits(" 192.168.1.130 = bedroom ;192.168.1.128=living room\n\n")
	if len(us) != 2 || us[0].Host != "192.168.1.130" || us[0].Room != "bedroom" || us[1].Room != "living room" {
		t.Fatalf("%+v", us)
	}
}

func TestNear(t *testing.T) {
	if !near("7.0map[]", "7.1map[]", 0.5) || near("7.0map[]", "7.6map[]", 0.5) || near("on", "off", 0.5) {
		t.Fatal("near")
	}
}

// Its Settings card (the user, 2026-12-06: as Tuya's, a unit given its room): a unit added by its address (it must
// answer), its room changed, taken out; each kept (a new process has them) and told to the card (prana_state, with her
// rooms from the map she gave). CONTROL: an address where no unit answers is refused.
func TestItsCardSetsTheUnitsAndTheirRooms(t *testing.T) {
	bed := newFake("badriom")
	nina, posted := fakeNina(t)
	dir := t.TempDir()
	p := &Plugin{Nina: nina, Data: dir}
	p.takeRooms(`{"rooms":{"r1":{"name":"bedroom"},"r2":{"name":"living room"}}}`)
	host := bed.serve(t)
	post := func(path, body string) int {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		w := httptest.NewRecorder()
		p.ui(w, req)
		return w.Code
	}
	if c := post("/ui/add", `{"host":"`+host+`","room":"Bedroom"}`); c != 200 {
		t.Fatalf("add: %d %s", c, posted())
	}
	if c := post("/ui/add", `{"host":"127.0.0.1:1","room":"attic"}`); c == 200 {
		t.Fatal("CONTROL: an address with no unit was added")
	}
	if c := post("/ui/room", `{"host":"`+host+`","room":"living room"}`); c != 200 {
		t.Fatalf("room: %d", c)
	}
	q := &Plugin{Data: dir}
	q.load()
	if len(q.Units) != 1 || q.Units[0].Room != "living room" || len(q.rooms) != 2 {
		t.Fatalf("not kept: %+v rooms %v", q.Units, q.rooms)
	}
	ev := strings.Join(posted(), "\n")
	if !strings.Contains(ev, `plugin_event`) || !strings.Contains(ev, `prana_state`) || !strings.Contains(ev, `"rooms":["bedroom","living room"]`) {
		t.Errorf("its card was told: %s", ev)
	}
	if c := post("/ui/remove", `{"host":"`+host+`"}`); c != 200 {
		t.Fatalf("remove: %d", c)
	}
	q.load()
	if len(q.Units) != 0 {
		t.Fatalf("not taken out: %+v", q.Units)
	}
}
