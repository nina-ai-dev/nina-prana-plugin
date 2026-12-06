// nina-prana: the person's Prana recuperators for Nina (the user, 2026-12-06: the ventilation without Home Assistant,
// "just local Wi-Fi and absolutely open"). Its own process, one of her home's providers (nina-live app/homes.go):
// each unit its settings name joins her home's map as a ventilation unit (kind unit, its prefix), her rules' commands
// to it come back here (nina_home_do), and its readings go to her world (home_event) under the entities her world
// reads for a unit: fan.<prefix>_supply_fan, fan.<prefix>_extract_fan (on/off, preset_mode night or boost),
// switch.<prefix>_heater, switch.<prefix>_winter, sensor.<prefix>_outside_temperature.
//
// Its environment (Nina sets it): NINA_PLUGIN_LISTEN, NINA_URL, NINA_PLUGIN_TOKEN, NINA_PLUGIN_CONFIG (its settings,
// JSON: units, "HOST=ROOM, HOST=ROOM", e.g. "192.168.1.130=bedroom, 192.168.1.128=living room").
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nina-ai-dev/nina-prana-plugin/prana"
)

const version = "0.2.0"

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

// Unit is one recuperator as its settings give it: its address, the room the person gave it.
type Unit struct {
	Host, Room string
	c          *prana.Client
	label      string // what the unit calls itself (its /info label)
	prefix     string // its entities' prefix: prana_<label>
}

// parseUnits reads "HOST=ROOM, HOST=ROOM" (a semicolon or a newline also separates them).
func parseUnits(s string) []*Unit {
	var out []*Unit
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
		host, room, _ := strings.Cut(strings.TrimSpace(part), "=")
		if host = strings.TrimSpace(host); host == "" {
			continue
		}
		out = append(out, &Unit{Host: host, Room: strings.TrimSpace(room), c: &prana.Client{Host: host}})
	}
	return out
}

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	return strings.Trim(notSlug.ReplaceAllString(strings.ToLower(s), "_"), "_")
}

// Plugin is the process: its units, Nina's panel, what it last told her world.
type Plugin struct {
	Units []*Unit
	Nina  *Nina
	Data  string   // its own folder (NINA_PLUGIN_DATA): units.json, the units as its Settings card set them; rooms.json
	rooms []string // her home's rooms (the last map she gave at discovery), for its card
	mu    sync.Mutex
	sent  map[string]sentState
	last  map[string]prana.State // unit prefix → its state last read
}

type sentState struct {
	state string
	at    time.Time
}

// ident reads each unit's label (its name) once it answers; its prefix from it (else from its address).
func (p *Plugin) ident(ctx context.Context) {
	for _, u := range p.Units {
		if u.prefix != "" {
			continue
		}
		i, err := u.c.Info(ctx)
		if err != nil {
			log.Printf("%s: %v", u.Host, err)
			continue
		}
		u.label = i.Label
		name := i.Label
		if name == "" {
			name = u.Host
		}
		u.prefix = "prana_" + slug(name)
		log.Printf("%s: %q (model %d, firmware %d): %s, room %q", u.Host, i.Label, i.Model, i.Firmware, u.prefix, u.Room)
	}
}

// discover: its units for her home's map (nina_home_discover). prev: her last map, whose rooms its card offers.
func (p *Plugin) discover(ctx context.Context, prev string) map[string]any {
	p.takeRooms(prev)
	p.ident(ctx)
	devs := []map[string]any{}
	n := 0
	for _, u := range p.Units {
		if u.prefix == "" {
			continue
		}
		n++
		devs = append(devs, map[string]any{"kind": "unit", "name": u.label, "room": u.Room, "prefix": u.prefix})
	}
	return map[string]any{"devices": devs, "summary": fmt.Sprintf("%d of %d Prana units answer", n, len(p.Units))}
}

func (p *Plugin) unit(prefix string) *Unit {
	for _, u := range p.Units {
		if u.prefix != "" && u.prefix == prefix {
			return u
		}
	}
	return nil
}

// do: a rule's command to one of its units (nina_home_do: kind unit, op on|off|preset|heater|winter, value; entity
// its prefix), as Home Assistant's plugin took them for its fans: on and off both fans, preset night, boost or normal,
// heater and winter a switch.
func (p *Plugin) do(ctx context.Context, args map[string]any) (bool, error) {
	kind, _ := args["kind"].(string)
	op, _ := args["op"].(string)
	prefix, _ := args["entity"].(string)
	u := p.unit(prefix)
	if kind != "unit" || u == nil {
		return false, fmt.Errorf("no unit %q (kind %q)", prefix, kind)
	}
	var err error
	switch op {
	case "on", "off":
		err = u.c.Power(ctx, op == "on")
	case "preset":
		v, _ := args["value"].(string)
		err = u.c.Preset(ctx, v)
	case "heater", "winter":
		on, _ := args["value"].(bool)
		err = u.c.Switch(ctx, op, on)
	default:
		return false, fmt.Errorf("no unit op %q", op)
	}
	if err != nil {
		return false, err
	}
	go func() { time.Sleep(time.Second); p.poll(context.Background(), true) }() // its new state to her world at once
	return true, nil
}

// states: what her world reads of a unit (entity → state, attributes).
func states(prefix string, s prana.State) []entityState {
	onoff := func(b bool) string {
		if b {
			return "on"
		}
		return "off"
	}
	preset := map[string]any{}
	if p := s.Preset(); p != "normal" {
		preset["preset_mode"] = p
	}
	out := []entityState{
		{"fan." + prefix + "_supply_fan", onoff(s.SupplyOn()), preset},
		{"fan." + prefix + "_extract_fan", onoff(s.ExtractOn()), preset},
		{"switch." + prefix + "_heater", onoff(s.Heater), nil},
		{"switch." + prefix + "_winter", onoff(s.Winter), nil},
	}
	if s.Outside != nil {
		out = append(out, entityState{"sensor." + prefix + "_outside_temperature", fmt.Sprintf("%.1f", float64(*s.Outside)/10),
			map[string]any{"unit_of_measurement": "°C", "device_class": "temperature"}})
	}
	return out
}

type entityState struct {
	entity, state string
	attrs         map[string]any
}

// poll reads each unit and tells her world what changed (or what it last told half an hour ago); a unit that does not
// answer is unavailable. force: everything again.
func (p *Plugin) poll(ctx context.Context, force bool) {
	p.ident(ctx)
	for _, u := range p.Units {
		if u.prefix == "" {
			continue
		}
		c, cancel := context.WithTimeout(ctx, 8*time.Second)
		s, err := u.c.State(c)
		cancel()
		var es []entityState
		if err != nil {
			log.Printf("%s: %v", u.prefix, err)
			for _, e := range []string{"fan.%s_supply_fan", "fan.%s_extract_fan"} {
				es = append(es, entityState{fmt.Sprintf(e, u.prefix), "unavailable", nil})
			}
		} else {
			p.mu.Lock()
			if p.last == nil {
				p.last = map[string]prana.State{}
			}
			p.last[u.prefix] = s
			p.mu.Unlock()
			es = states(u.prefix, s)
		}
		for _, e := range es {
			p.tell(e, force)
		}
	}
}

func (p *Plugin) tell(e entityState, force bool) {
	key := e.state + fmt.Sprint(e.attrs)
	p.mu.Lock()
	if p.sent == nil {
		p.sent = map[string]sentState{}
	}
	was, ok := p.sent[e.entity]
	p.mu.Unlock()
	if !force && ok && was.state == key && time.Since(was.at) < 30*time.Minute {
		return
	}
	if !force && ok && strings.HasPrefix(e.entity, "sensor.") && time.Since(was.at) < 10*time.Minute && near(was.state, key, 0.5) {
		return // a temperature that moved less than half a degree: not a reading her world needs every ten seconds
	}
	attrs := e.attrs
	if attrs == nil {
		attrs = map[string]any{}
	}
	ev := map[string]any{"kind": "ha_state", "ha": map[string]any{"entity_id": e.entity, "state": e.state, "attributes": attrs}}
	if err := p.Nina.do("home_event", map[string]any{"event": ev}); err != nil {
		log.Printf("her world: %v", err)
		return
	}
	p.mu.Lock()
	p.sent[e.entity] = sentState{key, time.Now()}
	p.mu.Unlock()
}

// units: the units now, for her tasks (prana_units, read only).
func (p *Plugin) unitsNow(ctx context.Context) string {
	p.poll(ctx, false)
	p.mu.Lock()
	defer p.mu.Unlock()
	var b strings.Builder
	for _, u := range p.Units {
		s, ok := p.last[u.prefix]
		name := u.label
		if name == "" {
			name = u.Host
		}
		if !ok {
			fmt.Fprintf(&b, "%s (%s): not answering\n", name, u.Room)
			continue
		}
		run := "stopped"
		if s.SupplyOn() || s.ExtractOn() {
			run = fmt.Sprintf("running (supply %d, extract %d of %d)", s.Supply.Speed, s.Extract.Speed, max(s.Supply.MaxSpeed/10, 1))
		}
		fmt.Fprintf(&b, "%s (%s): %s, %s", name, u.Room, run, s.Preset())
		if s.Heater {
			b.WriteString(", heater on")
		}
		if s.Winter {
			b.WriteString(", winter mode")
		}
		if s.Outside != nil {
			fmt.Fprintf(&b, ", outside %.1f °C", float64(*s.Outside)/10)
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

func main() {
	log.SetFlags(log.Ltime)
	listen := env("NINA_PLUGIN_LISTEN", "127.0.0.1:8793")
	nina := &Nina{URL: strings.TrimRight(env("NINA_URL", "http://127.0.0.1:8770"), "/"), Token: os.Getenv("NINA_PLUGIN_TOKEN")}
	var cfg struct {
		Units string `json:"units"`
	}
	if s := os.Getenv("NINA_PLUGIN_CONFIG"); s != "" && s != "null" {
		if err := json.Unmarshal([]byte(s), &cfg); err != nil {
			log.Fatalf("its config: %v", err)
		}
	}
	p := &Plugin{Units: parseUnits(cfg.Units), Nina: nina, Data: env("NINA_PLUGIN_DATA", ".")}
	p.load() // the units as its Settings card last set them, over its config's
	if len(p.Units) == 0 {
		log.Print("no units yet: its Settings card takes them (HOST=ROOM, HOST=ROOM)")
	}
	ctx := context.Background()
	go func() {
		for {
			p.poll(ctx, false)
			time.Sleep(10 * time.Second)
		}
	}()
	mux := http.NewServeMux()
	mux.Handle("/mcp", &MCP{Tools: p.tools()})
	mux.HandleFunc("/ui/", p.ui)
	log.Printf("nina-prana %s: MCP at http://%s/mcp; %d units; her panel %s", version, listen, len(p.Units), nina.URL)
	log.Fatal(http.ListenAndServe(listen, mux))
}

func (p *Plugin) tools() []Tool {
	obj := map[string]any{"type": "object", "properties": map[string]any{}}
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	return []Tool{
		{Name: "nina_home_discover", Description: "Nina's own: its units for her home's map (each ventilation unit, its room)", Schema: obj,
			Call: func(ctx context.Context, a map[string]any) (string, bool) {
				prev, _ := a["prev"].(string)
				return js(p.discover(ctx, prev)), false
			}},
		{Name: "nina_home_wire", Description: "Nina's own: what it brings (commands to its units, their readings)", Schema: obj,
			Call: func(context.Context, map[string]any) (string, bool) { return `{"device":true,"watch":true}`, false }},
		{Name: "nina_home_do", Description: "Nina's own: a rule's command to one of its units (its prefix)", Schema: obj,
			Call: func(ctx context.Context, a map[string]any) (string, bool) {
				ok, err := p.do(ctx, a)
				if err != nil {
					log.Printf("her rules' command %v: %v", a, err)
				}
				return js(map[string]bool{"ok": ok}), false
			}},
		{Name: "prana_units", Description: "The person's Prana ventilation units now: each one running or stopped, its fans' speeds, its mode (normal, night, boost), heater and winter mode, the outside temperature it reads. Read only.",
			Schema: obj, Call: func(ctx context.Context, _ map[string]any) (string, bool) { return p.unitsNow(ctx), false }},
	}
}

// Nina is her panel, as this plugin calls it.
type Nina struct {
	URL, Token string
	HTTP       *http.Client
}

func (n *Nina) do(action string, arg map[string]any) error {
	arg["token"] = n.Token
	a, _ := json.Marshal(arg)
	body, _ := json.Marshal(map[string]string{"action": action, "arg": string(a)})
	hc := n.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := hc.Post(n.URL+"/api/do", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error string }
		json.NewDecoder(resp.Body).Decode(&e)
		return fmt.Errorf("%s: %s %s", action, resp.Status, e.Error)
	}
	return nil
}

// Tool is one MCP tool.
type Tool struct {
	Name, Description string
	Schema            map[string]any
	Call              func(ctx context.Context, args map[string]any) (string, bool)
}

// MCP serves its tools over streamable HTTP (JSON-RPC), as Nina's other plugin processes do.
type MCP struct{ Tools []Tool }

func (s *MCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST JSON-RPC", http.StatusMethodNotAllowed)
		return
	}
	var q struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&q); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(q.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	out := map[string]any{"jsonrpc": "2.0", "id": q.ID}
	switch q.Method {
	case "initialize":
		b := make([]byte, 8)
		rand.Read(b)
		w.Header().Set("Mcp-Session-Id", hex.EncodeToString(b))
		out["result"] = map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": "nina-prana", "version": version}}
	case "ping":
		out["result"] = map[string]any{}
	case "tools/list":
		ts := []map[string]any{}
		for _, t := range s.Tools {
			ts = append(ts, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.Schema})
		}
		out["result"] = map[string]any{"tools": ts}
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		json.Unmarshal(q.Params, &p)
		text, isErr := "no tool "+p.Name, true
		for _, t := range s.Tools {
			if t.Name == p.Name {
				text, isErr = t.Call(r.Context(), p.Arguments)
			}
		}
		out["result"] = map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isErr}
	default:
		out["error"] = map[string]any{"code": -32601, "message": "no method " + q.Method}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// near: two readings' numbers (each the start of its key) within d of each other.
func near(a, b string, d float64) bool {
	var x, y float64
	if _, err := fmt.Sscan(a, &x); err != nil {
		return false
	}
	if _, err := fmt.Sscan(b, &y); err != nil {
		return false
	}
	return x-y < d && y-x < d
}

// --- its Settings card (web/prana-card.js): the units, each one's room; it calls /ui/... through her panel
// (plugin_call) and hears prana_state.

type savedUnit struct {
	Host string `json:"host"`
	Room string `json:"room"`
}

// load: units.json in its folder, when its card has saved one (else its config's units stand); rooms.json.
func (p *Plugin) load() {
	if b, err := os.ReadFile(filepath.Join(p.Data, "units.json")); err == nil {
		var us []savedUnit
		if json.Unmarshal(b, &us) == nil {
			p.Units = nil
			for _, u := range us {
				p.Units = append(p.Units, &Unit{Host: u.Host, Room: u.Room, c: &prana.Client{Host: u.Host}})
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(p.Data, "rooms.json")); err == nil {
		json.Unmarshal(b, &p.rooms)
	}
}

func (p *Plugin) save() error {
	us := []savedUnit{}
	for _, u := range p.Units {
		us = append(us, savedUnit{u.Host, u.Room})
	}
	b, _ := json.MarshalIndent(us, "", "  ")
	if err := os.MkdirAll(p.Data, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(p.Data, "units.json"), b, 0o600)
}

// takeRooms keeps her home's rooms from the map she gave (their names), for its card.
func (p *Plugin) takeRooms(prev string) {
	var m struct {
		Rooms map[string]struct {
			Name string `json:"name"`
		} `json:"rooms"`
	}
	if json.Unmarshal([]byte(prev), &m) != nil || len(m.Rooms) == 0 {
		return
	}
	var rs []string
	for _, r := range m.Rooms {
		if r.Name != "" {
			rs = append(rs, r.Name)
		}
	}
	sort.Strings(rs)
	p.mu.Lock()
	p.rooms = rs
	p.mu.Unlock()
	if b, err := json.Marshal(rs); err == nil && os.MkdirAll(p.Data, 0o700) == nil {
		os.WriteFile(filepath.Join(p.Data, "rooms.json"), b, 0o600)
	}
}

// state: what its card shows (prana_state): each unit, its room and what it reads now; her rooms.
func (p *Plugin) state(note string) map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	units := []map[string]any{}
	for _, u := range p.Units {
		d := map[string]any{"host": u.Host, "room": u.Room, "label": u.label}
		if s, ok := p.last[u.prefix]; ok && u.prefix != "" {
			d["on"] = s.SupplyOn() || s.ExtractOn()
			d["preset"] = s.Preset()
			d["speed"] = max(s.Supply.Speed, s.Extract.Speed)
			if s.Outside != nil {
				d["outside"] = float64(*s.Outside) / 10
			}
		} else {
			d["answering"] = false
		}
		units = append(units, d)
	}
	return map[string]any{"units": units, "rooms": append([]string(nil), p.rooms...), "note": note}
}

func (p *Plugin) tellState(note string) {
	if err := p.Nina.do("plugin_event", map[string]any{"kind": "prana_state", "data": p.state(note)}); err != nil {
		log.Printf("its card: %v", err)
	}
}

// ui: its card's calls (POST /ui/state | add {host, room} | room {host, room} | remove {host}); each answers with
// prana_state (a plugin event her panel streams). A unit's room joins her home's map at her next start.
func (p *Plugin) ui(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST", http.StatusMethodNotAllowed)
		return
	}
	var a struct{ Host, Room string }
	json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&a)
	a.Host, a.Room = strings.TrimSpace(a.Host), strings.ToLower(strings.TrimSpace(a.Room))
	note, err := "", error(nil)
	switch r.URL.Path {
	case "/ui/state":
		p.poll(r.Context(), false)
	case "/ui/add":
		if a.Host == "" {
			err = fmt.Errorf("its address on your Wi-Fi (192.168.1.130)")
			break
		}
		c := &prana.Client{Host: a.Host}
		i, e := c.Info(r.Context())
		if e != nil {
			err = fmt.Errorf("no Prana unit answers at %s (%v)", a.Host, e)
			break
		}
		p.mu.Lock()
		for _, u := range p.Units {
			if u.Host == a.Host {
				err = fmt.Errorf("%s is here already", a.Host)
			}
		}
		if err == nil {
			p.Units = append(p.Units, &Unit{Host: a.Host, Room: a.Room, c: c})
		}
		p.mu.Unlock()
		if err == nil {
			err = p.save()
			note = fmt.Sprintf("%q added: it joins her home at her next start", i.Label)
			p.poll(r.Context(), true)
		}
	case "/ui/room":
		p.mu.Lock()
		found := false
		for _, u := range p.Units {
			if u.Host == a.Host {
				u.Room, found = a.Room, true
			}
		}
		p.mu.Unlock()
		if !found {
			err = fmt.Errorf("no unit %s", a.Host)
			break
		}
		err = p.save()
		note = "its room: in her home at her next start"
	case "/ui/remove":
		p.mu.Lock()
		out := p.Units[:0]
		for _, u := range p.Units {
			if u.Host != a.Host {
				out = append(out, u)
			}
		}
		p.Units = out
		p.mu.Unlock()
		err = p.save()
		note = a.Host + " taken out: gone from her home at her next start"
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		note = err.Error()
	}
	p.tellState(note)
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	w.Write([]byte(`{}`))
}
