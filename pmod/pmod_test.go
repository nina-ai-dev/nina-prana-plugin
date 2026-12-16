package pmod

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// unitAPI is a Prana unit's local API as the vendor's firmware answers it (package prana's doc).
type unitAPI struct {
	mu    sync.Mutex
	label string
	state map[string]any
	posts []string
}

func newUnit(label string) *unitAPI {
	return &unitAPI{label: label, state: map[string]any{
		"supply":  map[string]any{"speed": 30, "is_on": true, "max_speed": 60},
		"extract": map[string]any{"speed": 30, "is_on": true, "max_speed": 60},
		"bounded": map[string]any{"speed": 30, "is_on": false, "max_speed": 60},
		"bound":   false, "heater": false, "winter": false, "night": false, "boost": false, "outside_temperature": 214}}
}

func (u *unitAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	defer u.mu.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /info":
		json.NewEncoder(w).Encode(map[string]any{"manufactureId": "x1", "fwVersion": 47, "pranaModel": 2, "label": u.label})
	case "GET /getState":
		json.NewEncoder(w).Encode(u.state)
	case "POST /setSpeedIsOn", "POST /setSwitch":
		b, _ := io.ReadAll(r.Body)
		u.posts = append(u.posts, r.URL.Path+" "+string(b))
		var a map[string]any
		json.Unmarshal(b, &a)
		if r.URL.Path == "/setSwitch" {
			u.state[a["switchType"].(string)] = a["value"]
		} else {
			u.state[a["fanType"].(string)].(map[string]any)["is_on"] = a["value"]
		}
	default:
		http.NotFound(w, r)
	}
}

// fake is Nina as the module meets her: her JSON, her background requests (ended by run), her actions, its files.
type fake struct {
	machine map[string]string // host facility's answers by query ("" refused)
	asked   []string
	env     map[string]string
	files   map[string][]byte
	rooms   string
	pending map[uint32][]byte
	next    uint32
	told    []string
	logged  []string
}

func newFake() *fake {
	return &fake{env: map[string]string{}, files: map[string][]byte{}, pending: map[uint32][]byte{}}
}

func (h *fake) JSON(doc []byte, path string, out []byte) (int, error) {
	d := json.NewDecoder(bytes.NewReader(doc))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return 0, err
	}
	cnt := strings.HasSuffix(path, "#")
	path = strings.TrimSuffix(path, "#")
	if path != "" {
		for _, seg := range strings.Split(path, ".") {
			switch x := v.(type) {
			case map[string]any:
				var ok bool
				if v, ok = x[seg]; !ok {
					return 0, errors.New("missing")
				}
			case []any:
				i, err := strconv.Atoi(seg)
				if err != nil || i < 0 || i >= len(x) {
					return 0, errors.New("missing")
				}
				v = x[i]
			default:
				return 0, errors.New("missing")
			}
		}
	}
	var b []byte
	switch x := v.(type) {
	case string:
		b = []byte(x)
	case map[string]any:
		if b, _ = json.Marshal(x); cnt {
			b = []byte(strconv.Itoa(len(x)))
		}
	case []any:
		if b, _ = json.Marshal(x); cnt {
			b = []byte(strconv.Itoa(len(x)))
		}
	default:
		b, _ = json.Marshal(x)
	}
	if len(b) > len(out) {
		return 0, errors.New("needs " + strconv.Itoa(len(b)) + " bytes")
	}
	return copy(out, b), nil
}

func (h *fake) HTTPStart(req []byte) (uint32, error) {
	if len(h.pending) >= 4 {
		return 0, errors.New("4 requests under way already")
	}
	h.next++
	h.pending[h.next] = bytes.Clone(req)
	return h.next, nil
}

// run ends every request under way, as nina_recv brings their ends.
func (h *fake) run(p *Plugin) {
	for id, req := range h.pending {
		delete(h.pending, id)
		head, body, _ := bytes.Cut(req, []byte("\n\n"))
		lines := strings.Split(string(head), "\n")
		method, url, _ := strings.Cut(lines[0], " ")
		r, _ := http.NewRequest(method, url, bytes.NewReader(body))
		c := &http.Client{Timeout: 2 * time.Second}
		resp, err := c.Do(r)
		if err != nil {
			p.Recv(id, RecvFailed, []byte("the network: no answer"))
			continue
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		p.Recv(id, RecvAnswer, append([]byte(strconv.Itoa(resp.StatusCode)+"\n"), b...))
	}
}

func (h *fake) Tell(action string, arg []byte) error {
	if !json.Valid(arg) {
		return errors.New("not JSON: " + string(arg))
	}
	h.told = append(h.told, action+" "+string(arg))
	return nil
}

func (h *fake) DataGet(name string, out []byte) (int, error) { return copy(out, h.files[name]), nil }
func (h *fake) DataSet(name string, b []byte) error {
	if !json.Valid(b) {
		return errors.New("not JSON: " + string(b))
	}
	h.files[name] = bytes.Clone(b)
	return nil
}
func (h *fake) Home(q string, out []byte) (int, error) { return copy(out, h.rooms), nil }

func (h *fake) Machine(q string, out []byte) (int, error) {
	h.asked = append(h.asked, q)
	a, ok := h.machine[q]
	if !ok {
		return 0, errors.New("host: it answers temperature, keep running")
	}
	return copy(out, a), nil
}
func (h *fake) Env(k string) string                    { return h.env[k] }
func (h *fake) Log(line string)                        { h.logged = append(h.logged, line) }

// has: a told action with every part in its argument.
func (h *fake) has(action string, parts ...string) bool {
	for _, t := range h.told {
		if !strings.HasPrefix(t, action+" ") {
			continue
		}
		ok := true
		for _, s := range parts {
			ok = ok && strings.Contains(t, s)
		}
		if ok {
			return true
		}
	}
	return false
}

// tick: a tick at now, and every request it started ended.
func tick(h *fake, p *Plugin, now time.Time) {
	p.Tick(now)
	h.run(p)
}

var t0 = time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)

func started(t *testing.T, units string) (*fake, *Plugin, *unitAPI, string) {
	t.Helper()
	u := newUnit("Living Room 1")
	srv := httptest.NewServer(u)
	t.Cleanup(srv.Close)
	addr := strings.TrimPrefix(srv.URL, "http://")
	h := newFake()
	h.env["NINA_PLUGIN_CONFIG"] = `{"units":"` + strings.ReplaceAll(units, "ADDR", addr) + `"}`
	h.rooms = `[{"slot":"living","name":"living room"},{"slot":"bed","name":"bedroom"}]`
	p := &Plugin{H: h}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	return h, p, u, addr
}

// Its config's unit is asked its name, then its state; its entities go to her world, its name kept with it
// (units.json, the process's file), and it is on her home's map with its room.
func TestAUnitNamedReadAndOnHerMap(t *testing.T) {
	h, p, _, addr := started(t, "ADDR=living room")
	tick(h, p, t0)                  // its name
	tick(h, p, t0.Add(time.Second)) // its state at once
	for _, e := range []string{`"fan.prana_living_room_1_supply_fan","state":"on"`, `"fan.prana_living_room_1_extract_fan","state":"on"`,
		`"switch.prana_living_room_1_heater","state":"off"`, `"sensor.prana_living_room_1_outside_temperature","state":"21.4"`} {
		if !h.has("home_event", e) {
			t.Errorf("her world: no %s in %v", e, h.told)
		}
	}
	if !strings.Contains(string(h.files["units.json"]), `"label":"Living Room 1"`) || !strings.Contains(string(h.files["units.json"]), addr) {
		t.Errorf("units.json: %s", h.files["units.json"])
	}
	out, _ := p.Tool("nina_home_discover", []byte(`{}`))
	var d struct {
		Devices []map[string]string
		Summary string
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil || len(d.Devices) != 1 || d.Devices[0]["prefix"] != "prana_living_room_1" ||
		d.Devices[0]["room"] != "living room" || d.Devices[0]["kind"] != "unit" || d.Summary != "1 of 1 Prana units answer" {
		t.Errorf("discover: %s (%v)", out, err)
	}
	if w, _ := p.Tool("prana_units", nil); !strings.Contains(w, "Living Room 1 (living room): running (supply 3, extract 3 of 6), normal, outside 21.4 °C") {
		t.Errorf("prana_units: %q", w)
	}
	// CONTROL: the same state ten seconds on is not given again
	n := len(h.told)
	tick(h, p, t0.Add(11*time.Second))
	if len(h.told) != n {
		t.Errorf("CONTROL: an unchanged state given again: %v", h.told[n:])
	}
}

// A rule's command is queued, sent in order, and its new state read a second after; a preset turns the other off.
func TestARulesCommandReachesTheUnit(t *testing.T) {
	h, p, u, _ := started(t, "ADDR=living room")
	tick(h, p, t0)
	tick(h, p, t0.Add(time.Second))
	if out, _ := p.Tool("nina_home_do", []byte(`{"kind":"unit","op":"off","entity":"prana_living_room_1"}`)); out != `{"ok":true}` {
		t.Fatalf("do: %s", out)
	}
	for i := 2; i < 6; i++ {
		tick(h, p, t0.Add(time.Duration(i)*time.Second))
	}
	if !h.has("home_event", `"fan.prana_living_room_1_supply_fan","state":"off"`) {
		t.Errorf("its new state not in her world: %v", h.told)
	}
	p.Tool("nina_home_do", []byte(`{"kind":"unit","op":"preset","value":"night","entity":"prana_living_room_1"}`))
	for i := 6; i < 10; i++ {
		tick(h, p, t0.Add(time.Duration(i)*time.Second))
	}
	want := []string{`/setSpeedIsOn {"value":false,"fanType":"supply"}`, `/setSpeedIsOn {"value":false,"fanType":"extract"}`,
		`/setSwitch {"switchType":"boost","value":false}`, `/setSwitch {"switchType":"night","value":true}`}
	if strings.Join(u.posts, "|") != strings.Join(want, "|") {
		t.Errorf("its posts:\n%v\nwant\n%v", u.posts, want)
	}
	// CONTROL: a unit it does not have, an op it does not know
	for _, a := range []string{`{"kind":"unit","op":"on","entity":"prana_kitchen"}`, `{"kind":"unit","op":"dance","entity":"prana_living_room_1"}`} {
		if out, _ := p.Tool("nina_home_do", []byte(a)); out != `{"ok":false}` {
			t.Errorf("CONTROL %s: %s", a, out)
		}
	}
}

// A unit that does not answer is unavailable in her world and on its card; a unit added on its card that does not
// answer is not kept. Its card hears each change as prana_state, with her rooms.
func TestAUnitThatDoesNotAnswer(t *testing.T) {
	h, p, _, _ := started(t, "ADDR=living room")
	tick(h, p, t0)
	tick(h, p, t0.Add(time.Second))
	p.units[0].host = "127.0.0.1:1" // gone from the network
	tick(h, p, t0.Add(12*time.Second))
	if !h.has("home_event", `"fan.prana_living_room_1_supply_fan","state":"unavailable"`) || !h.has("plugin_event", `"answering":false`) {
		t.Errorf("unavailable: %v", h.told)
	}
	if code, _ := p.UI("POST", "/ui/add", []byte(`{"host":"127.0.0.1:2","room":"Bedroom"}`)); code != 200 {
		t.Fatalf("add: %d", code)
	}
	tick(h, p, t0.Add(13*time.Second))
	if len(p.units) != 1 || !h.has("plugin_event", "no Prana unit answers at 127.0.0.1:2") {
		t.Errorf("an added unit that does not answer: %d units, %v", len(p.units), h.told[len(h.told)-1])
	}
	if code, _ := p.UI("POST", "/ui/state", []byte(`{}`)); code != 200 || !h.has("plugin_event", `"rooms":["bedroom","living room"]`) {
		t.Errorf("its card's rooms: %v", h.told[len(h.told)-1])
	}
	if code, _ := p.UI("POST", "/ui/add", []byte(`{"host":"127.0.0.1:1"}`)); code != 400 {
		t.Errorf("CONTROL: the same address added twice: %d", code)
	}
}

// A Nina that ran the process keeps its units: its units.json (no names in it) is read first, over its config's.
func TestTheProcesssUnitsKept(t *testing.T) {
	u := newUnit("Bedroom")
	srv := httptest.NewServer(u)
	defer srv.Close()
	h := newFake()
	h.files["units.json"] = []byte(`[{"host":"` + strings.TrimPrefix(srv.URL, "http://") + `","room":"bedroom"}]`)
	h.env["NINA_PLUGIN_CONFIG"] = `{"units":"192.0.2.1=kitchen"}`
	p := &Plugin{H: h}
	p.Start()
	if len(p.units) != 1 || p.units[0].room != "bedroom" {
		t.Fatalf("its units: %+v", p.units)
	}
	tick(h, p, t0)
	tick(h, p, t0.Add(time.Second))
	if !h.has("home_event", `"fan.prana_bedroom_supply_fan"`) {
		t.Errorf("her world: %v", h.told)
	}
	// its name kept now: at the next start its prefix is known before it answers (her map at once)
	p2 := &Plugin{H: h}
	p2.Start()
	if out, _ := p2.Tool("nina_home_discover", []byte(`{}`)); !strings.Contains(out, `"prefix":"prana_bedroom"`) {
		t.Errorf("discover at the next start: %s", out)
	}
}

// HOME-MODEL.md step 6: its units as the semantic world's discovered event takes them (a fan in the person's room,
// its preset a mode, its heater and winter mode settings), and an order of the world's carried as the unit's command.
func TestItsUnitsAsTheWorldTakesThem(t *testing.T) {
	h, p, u, _ := started(t, "ADDR=living room")
	tick(h, p, t0)
	tick(h, p, t0.Add(time.Second))
	out, _ := p.Tool("nina_home_discover", []byte(`{}`))
	var d struct {
		Home struct {
			Devices []struct {
				UID, Name, Kind, Entity string
				RoomName                string `json:"room_name"`
				Can                     []string
				Modes                   map[string]struct{ Options []string }
				Settings                []struct{ Entity string }
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil || len(d.Home.Devices) != 1 {
		t.Fatalf("its home: %s (%v)", out, err)
	}
	if x := d.Home.Devices[0]; x.Kind != "fan" || x.RoomName != "living room" || x.Entity != "fan.prana_living_room_1_supply_fan" ||
		len(x.Modes["preset_mode"].Options) != 3 || len(x.Settings) != 2 || x.Settings[0].Entity != "switch.prana_living_room_1_heater" {
		t.Fatalf("its unit: %+v", x)
	}
	for _, a := range []string{`{"act":"turn_off","entity":"fan.prana_living_room_1_supply_fan"}`,
		`{"act":"set","entity":"fan.prana_living_room_1_supply_fan","what":"preset_mode","value":"boost"}`,
		`{"act":"set","entity":"switch.prana_living_room_1_heater","what":"value","value":"on"}`} {
		if out, _ := p.Tool("nina_home_do", []byte(a)); out != `{"ok":true}` {
			t.Fatalf("%s: %s", a, out)
		}
	}
	for i := 2; i < 12; i++ {
		tick(h, p, t0.Add(time.Duration(i)*time.Second))
	}
	want := []string{`/setSpeedIsOn {"value":false,"fanType":"supply"}`, `/setSpeedIsOn {"value":false,"fanType":"extract"}`,
		`/setSwitch {"switchType":"night","value":false}`, `/setSwitch {"switchType":"boost","value":true}`,
		`/setSwitch {"switchType":"heater","value":true}`}
	if strings.Join(u.posts, "|") != strings.Join(want, "|") {
		t.Errorf("its posts:\n%v\nwant\n%v", u.posts, want)
	}
	for _, a := range []string{`{"act":"open","entity":"fan.prana_living_room_1_supply_fan"}`, `{"act":"turn_on","entity":"fan.prana_kitchen_supply_fan"}`,
		`{"act":"set","entity":"switch.prana_living_room_1_heater","what":"value","value":"warm"}`} {
		if out, _ := p.Tool("nina_home_do", []byte(a)); out != `{"ok":false}` {
			t.Errorf("CONTROL %s: %s", a, out)
		}
	}
}
