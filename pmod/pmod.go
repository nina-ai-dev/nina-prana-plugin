// Package pmod is the prana plugin as a WASM module on Nina's contract (nina-live wasmplug/ABI.md): the person's
// Prana recuperators on their own local HTTP API (package prana says the API), one of her home's providers. The
// process (cmd/nina-prana) did the same with net/http and goroutines; here Nina calls it and it keeps its own
// schedule:
//
//   - Tick, every second: every ten seconds each unit asked its state (GET /getState; GET /info first, for its name),
//     its commands sent one after the other; all in the background (http_start, eight seconds at most), so a unit
//     that does not answer never holds her calls;
//   - Recv: a request's end. A state read goes to her world as its entities' states (home_event: fan.prana_<name>_
//     supply_fan, …_extract_fan, switch.…_heater, …_winter, sensor.…_outside_temperature), each when it changed or
//     half an hour after it was last given, a temperature only when it moved half a degree or ten minutes passed;
//   - Tool: nina_home_discover (its units for her home's map), nina_home_wire, nina_home_do (a rule's command: on, off,
//     preset night|boost|normal, heater, winter: queued, "ok" once queued, its new state read a second after),
//     prana_units (the units now, in words);
//   - its own self-check (health.go): its link told to her when it changes (plugin_health: unreachable when none of
//     its units is found on the network, each named; well when one answers);
//   - UI: its Settings card (web/prana-card.js): /ui/state, /ui/add, /ui/room, /ui/remove, /ui/scan (its units looked
//     for on the local network by Nina's host("scan _prana._tcp"), scan.go); each answered as the event prana_state.
//
// Its units are the process's files in its data folder (units.json, rooms.json), so a Nina that ran the process keeps
// them; before any, the units its config gives (units: "HOST=ROOM, HOST=ROOM").
package pmod

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	every   = 10 * time.Second // each unit's state read
	refresh = 30 * time.Minute // a state given again though unchanged
	tempGap = 10 * time.Minute // a temperature that moved less than half a degree, not given again before
	timeout = "8"              // a unit's answer waited for, in seconds (Nina-Timeout)
)

// State is what a unit's /getState says (tenths of °C; the fans' speeds in tenths of a step).
type State struct {
	SupplyOn, ExtractOn, BoundOn, Bound bool
	Supply, Extract, MaxSpeed           int
	Heater, Winter, Night, Boost        bool
	Outside                             int
	HasOutside                          bool
}

func (s State) supplyOn() bool  { return s.Bound && s.BoundOn || !s.Bound && s.SupplyOn }
func (s State) extractOn() bool { return s.Bound && s.BoundOn || !s.Bound && s.ExtractOn }

// Preset: night, boost or normal.
func (s State) Preset() string {
	switch {
	case s.Night:
		return "night"
	case s.Boost:
		return "boost"
	}
	return "normal"
}

type post struct{ path, body string }

// unit is one recuperator.
type unit struct {
	host, room, label string
	prefix            string // its entities' prefix: prana_<its label>; "" until it said its name
	st                State
	read              time.Time // when its state was last read (zero: never)
	err               string    // its last failure
	misses            int       // its reads in a row without an answer (health.go)
	busy              uint32    // its request under way (0: none)
	queue             []post    // its commands, sent one after the other
	adding            bool      // added on its card, its /info not answered yet
}

// a request under way: its unit and what it is.
type pending struct {
	u    *unit
	what string // info | state | post
}

// Plugin is its state.
type Plugin struct {
	H     Host
	units []*unit
	rooms []string
	reqs  map[uint32]pending
	next  time.Time         // the next read
	now   time.Time         // the last tick's
	sent  map[string]sentTo // her world: each entity's state as last given
	note  string            // its card's last line
	// its own self-check (health.go): its link as its units say, as Nina was last told, and when to ask her again
	link, toldLink health
	tellAfter      time.Time
	unsetRefused   bool // she refused the link value unset (an older Nina): not told again (health.go)
	// its look for units on the local network (scan.go): going on, when last asked, what it found
	scanning bool
	scanAsk  time.Time
	found    []found
}

type sentTo struct {
	state string
	at    time.Time
}

var fileBuf [16 << 10]byte

// Start reads its units: its files, else its config's first list.
func (p *Plugin) Start() error {
	p.reqs, p.sent = map[uint32]pending{}, map[string]sentTo{}
	if n, err := p.H.DataGet("units.json", fileBuf[:]); err == nil && n > 0 {
		doc := fileBuf[:n]
		for i := range count(p.H, doc, "") {
			at := strconv.Itoa(i)
			if h := strings.TrimSpace(str(p.H, doc, at+".host")); h != "" {
				u := &unit{host: h, room: str(p.H, doc, at+".room"), label: str(p.H, doc, at+".label")}
				u.prefix = prefixOf(u.label)
				p.units = append(p.units, u)
			}
		}
	} else if cfg := p.H.Env("NINA_PLUGIN_CONFIG"); cfg != "" && cfg != "null" {
		for _, part := range strings.FieldsFunc(str(p.H, []byte(cfg), "units"), func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
			h, room, _ := strings.Cut(strings.TrimSpace(part), "=")
			if h = strings.TrimSpace(h); h != "" {
				p.units = append(p.units, &unit{host: h, room: strings.TrimSpace(room)})
			}
		}
	}
	if n, err := p.H.DataGet("rooms.json", fileBuf[:]); err == nil && n > 0 {
		for i := range count(p.H, fileBuf[:n], "") {
			p.rooms = append(p.rooms, str(p.H, fileBuf[:n], strconv.Itoa(i)))
		}
	}
	if len(p.units) == 0 {
		p.H.Log("no units yet: its Settings card takes them (an address and a room)")
	}
	return nil
}

// prefixOf is a unit's entities' prefix from its name ("" without one).
func prefixOf(label string) string {
	var b []byte
	for _, c := range []byte(strings.ToLower(label)) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			b = append(b, c)
		} else if len(b) > 0 && b[len(b)-1] != '_' {
			b = append(b, '_')
		}
	}
	s := strings.TrimRight(string(b), "_")
	if s == "" {
		return ""
	}
	return "prana_" + s
}

// Tick: its reads when due, each unit's next command.
func (p *Plugin) Tick(now time.Time) {
	p.now = now
	due := !now.Before(p.next)
	if due {
		p.next = now.Add(every)
	}
	if p.scanning && now.Sub(p.scanAsk) >= time.Second { // its look going on: what it found so far, to its card
		p.scan(false)
		p.tellCard()
	}
	for _, u := range p.units {
		if u.busy != 0 {
			continue
		}
		switch {
		case u.prefix == "" && (due || u.adding):
			p.start(u, "info", "GET", "/info", "")
		case len(u.queue) > 0:
			c := u.queue[0]
			p.start(u, "post", "POST", c.path, c.body)
		case due && u.prefix != "":
			p.start(u, "state", "GET", "/getState", "")
		}
	}
	if p.link.link == "" {
		p.judge() // with no units it is not set up: said at its first tick (a unit's first read says the rest)
	}
	p.tellHealth() // what she did not take yet (she was starting)
}

var reqBuf [1 << 10]byte

func (p *Plugin) start(u *unit, what, method, path, body string) {
	h := u.host
	if !strings.Contains(h, "://") {
		h = "http://" + h
	}
	r := append(append(append(append(reqBuf[:0], method...), ' '), strings.TrimRight(h, "/")...), path...)
	r = append(append(r, "\nNina-Timeout: "...), timeout...)
	if body != "" {
		r = append(r, "\nContent-Type: application/json"...)
	}
	r = append(append(r, '\n', '\n'), body...)
	id, err := p.H.HTTPStart(r)
	if err != nil { // four under way already: the next tick
		return
	}
	u.busy = id
	p.reqs[id] = pending{u, what}
}

// Recv is a request's end (nina_recv).
func (p *Plugin) Recv(id uint32, kind int, b []byte) {
	r, ok := p.reqs[id]
	if !ok {
		return
	}
	delete(p.reqs, id)
	u := r.u
	u.busy = 0
	if !slices.Contains(p.units, u) { // removed on its card meanwhile
		return
	}
	status, body := 0, []byte(nil)
	if kind == RecvAnswer {
		line, rest, _ := strings.Cut(string(b), "\n")
		status, _ = strconv.Atoi(line)
		body = []byte(rest)
	}
	var err error
	switch {
	case kind != RecvAnswer:
		err = errors.New(string(b))
	case status != 200:
		err = errors.New(r.what + ": HTTP " + strconv.Itoa(status))
	}
	switch r.what {
	case "info":
		p.info(u, body, err)
	case "state":
		p.state(u, body, err)
	case "post":
		sent := ""
		if len(u.queue) > 0 {
			sent, u.queue = u.queue[0].path+" "+u.queue[0].body, u.queue[1:]
		}
		if err != nil {
			p.H.Log(u.prefix + ": its command " + sent + ": " + err.Error())
			u.queue = nil // the rest of a command is not sent after a failure
		}
		if len(u.queue) == 0 {
			p.next = p.now.Add(time.Second) // its new state read at once
		}
	}
}

func (p *Plugin) info(u *unit, body []byte, err error) {
	if err == nil {
		u.label = strings.TrimSpace(str(p.H, body, "label"))
		name := u.label
		if name == "" {
			name = u.host
		}
		u.prefix = prefixOf(name)
		if u.label == "" {
			u.label = u.host
		}
		u.err = ""
		p.H.Log(u.host + ": \"" + u.label + "\": " + u.prefix + ", room \"" + u.room + "\"")
		if u.adding {
			u.adding, p.note = false, "\""+u.label+"\" added: it joins her home at her next start"
		}
		p.save()
		p.next = p.now // its state at once
		p.tellCard()
		return
	}
	u.err = err.Error()
	if u.adding { // a unit added on its card that does not answer is not kept
		p.units = slices.DeleteFunc(p.units, func(x *unit) bool { return x == u })
		p.note = "no Prana unit answers at " + u.host + " (" + u.err + ")"
		p.tellCard()
		return
	}
	u.misses++
	p.judge()
}

func (p *Plugin) state(u *unit, body []byte, err error) {
	if err != nil {
		if u.err == "" {
			p.H.Log(u.prefix + ": " + err.Error())
		}
		u.err = err.Error()
		u.misses++
		p.give(u.prefix, "fan."+u.prefix+"_supply_fan", "unavailable", "")
		p.give(u.prefix, "fan."+u.prefix+"_extract_fan", "unavailable", "")
		p.tellCard()
		p.judge()
		return
	}
	b := func(path string) bool { return str(p.H, body, path) == "true" }
	n := func(path string) int { v, _ := num(p.H, body, path); return v }
	s := State{SupplyOn: b("supply.is_on"), ExtractOn: b("extract.is_on"), BoundOn: b("bounded.is_on"), Bound: b("bound"),
		Supply: n("supply.speed"), Extract: n("extract.speed"), MaxSpeed: n("supply.max_speed"),
		Heater: b("heater"), Winter: b("winter"), Night: b("night"), Boost: b("boost")}
	s.Outside, s.HasOutside = num(p.H, body, "outside_temperature")
	changed := u.read.IsZero() || s != u.st || u.err != ""
	u.st, u.read, u.err, u.misses = s, p.now, "", 0
	p.judge()
	onoff := func(v bool) string {
		if v {
			return "on"
		}
		return "off"
	}
	preset := ""
	if pr := s.Preset(); pr != "normal" {
		preset = pr
	}
	p.give(u.prefix, "fan."+u.prefix+"_supply_fan", onoff(s.supplyOn()), preset)
	p.give(u.prefix, "fan."+u.prefix+"_extract_fan", onoff(s.extractOn()), preset)
	p.give(u.prefix, "switch."+u.prefix+"_heater", onoff(s.Heater), "")
	p.give(u.prefix, "switch."+u.prefix+"_winter", onoff(s.Winter), "")
	if s.HasOutside {
		p.give(u.prefix, "sensor."+u.prefix+"_outside_temperature", string(tenths(nil, s.Outside)), "")
	}
	if changed {
		p.tellCard()
	}
}

var evBuf [1 << 10]byte

// give: an entity's state to her world when it changed, or half an hour on (a temperature: when it moved half a degree
// or ten minutes passed).
func (p *Plugin) give(prefix, entity, state, preset string) {
	k := state + "|" + preset
	if was, ok := p.sent[entity]; ok {
		if was.state == k && p.now.Sub(was.at) < refresh {
			return
		}
		if strings.HasPrefix(entity, "sensor.") && p.now.Sub(was.at) < tempGap && near(was.state, k) {
			return
		}
	}
	b := append(evBuf[:0], `{"event":{"kind":"ha_state","ha":{`...)
	b = field(field(b, "entity_id", entity), "state", state)
	b = append(key(b, "attributes"), '{')
	switch {
	case preset != "":
		b = field(b, "preset_mode", preset)
	case strings.HasPrefix(entity, "sensor."):
		b = field(field(b, "unit_of_measurement", "°C"), "device_class", "temperature")
	}
	b = append(b, "}}}}"...)
	if err := p.H.Tell("home_event", b); err != nil {
		if e := err.Error(); !strings.Contains(e, "not her home") && !strings.Contains(e, "not a plugin's action") {
			p.H.Log("her world: " + e)
		}
		return
	}
	p.sent[entity] = sentTo{k, p.now}
}

// near: two temperatures ("21.4|") less than half a degree apart.
func near(a, b string) bool {
	x, e1 := strconv.ParseFloat(strings.TrimSuffix(a, "|"), 64)
	y, e2 := strconv.ParseFloat(strings.TrimSuffix(b, "|"), 64)
	return e1 == nil && e2 == nil && x-y < 0.5 && y-x < 0.5
}

func (p *Plugin) unit(prefix string) *unit {
	for _, u := range p.units {
		if u.prefix != "" && u.prefix == prefix {
			return u
		}
	}
	return nil
}

// worldHome: its units as the semantic world's discovered event takes them (nina-narratives
// methodology/HOME-MODEL.md step 6; its source is hers to give): each a fan in the room the person gave it (by its
// name: it has no rooms of its own), switched on and off (its supply fan's state), its preset a mode, its heater and
// winter mode settings of it.
func (p *Plugin) worldHome(b []byte) []byte {
	b = append(b, `{"devices":[`...)
	n := 0
	for _, u := range p.units {
		if u.prefix == "" {
			continue
		}
		if n > 0 {
			b = append(b, ',')
		}
		n++
		b = append(b, '{')
		b = field(field(field(b, "uid", u.prefix), "name", u.label), "kind", "fan")
		if u.room != "" {
			b = field(b, "room_name", u.room)
		}
		b = field(b, "entity", "fan."+u.prefix+"_supply_fan")
		b = append(key(b, "can"), `["power","mode"]`...)
		b = append(key(b, "read"), `{"power":{"off":"off","*":"on"}}`...)
		b = append(key(b, "modes"), `{"preset_mode":{"options":["normal","night","boost"],"from":"preset_mode"}}`...)
		b = append(key(b, "settings"), '[')
		for i, s := range []string{"heater", "winter"} {
			if i > 0 {
				b = append(b, ',')
			}
			b = append(b, '{')
			b = field(field(field(b, "uid", u.prefix+"_"+s), "name", s), "entity", "switch."+u.prefix+"_"+s)
			b = append(key(b, "options"), `["on","off"]`...)
			b = append(b, '}')
		}
		b = append(b, ']', '}')
	}
	return append(b, `]}`...)
}

// order: an order of the world's (act on entity; set: what, value) as a unit's command (its prefix, op, value).
func (p *Plugin) order(act, entity, what, value string) (prefix, op, v string, ok bool) {
	for _, u := range p.units {
		if u.prefix == "" {
			continue
		}
		switch entity {
		case "fan." + u.prefix + "_supply_fan":
			switch {
			case act == "turn_on" || act == "turn_off":
				return u.prefix, strings.TrimPrefix(act, "turn_"), "", true
			case act == "set" && what == "preset_mode":
				return u.prefix, "preset", value, true
			}
		case "switch." + u.prefix + "_heater", "switch." + u.prefix + "_winter":
			on := value == "on"
			switch act {
			case "turn_on", "turn_off":
				on = act == "turn_on"
			case "set":
				if value != "on" && value != "off" {
					return "", "", "", false
				}
			default:
				return "", "", "", false
			}
			return u.prefix, strings.TrimPrefix(entity, "switch."+u.prefix+"_"), strconv.FormatBool(on), true
		}
	}
	return "", "", "", false
}

// do queues a rule's command to a unit (nina_home_do: kind unit, entity its prefix, op, value; or an order of the
// world's: act on its entity).
func (p *Plugin) do(args []byte) error {
	if act := str(p.H, args, "act"); act != "" {
		prefix, op, v, ok := p.order(act, str(p.H, args, "entity"), str(p.H, args, "what"), str(p.H, args, "value"))
		if !ok {
			return errors.New("no order " + act + " for \"" + str(p.H, args, "entity") + "\"")
		}
		return p.command(prefix, op, v)
	}
	if str(p.H, args, "kind") != "unit" {
		return errors.New("no unit \"" + str(p.H, args, "entity") + "\"")
	}
	return p.command(str(p.H, args, "entity"), str(p.H, args, "op"), str(p.H, args, "value"))
}

// command queues a unit's command (its prefix, op, value).
func (p *Plugin) command(prefix, op, v string) error {
	u := p.unit(prefix)
	if u == nil {
		return errors.New("no unit \"" + prefix + "\"")
	}
	sw := func(name string, on bool) post {
		return post{"/setSwitch", `{"switchType":"` + name + `","value":` + strconv.FormatBool(on) + `}`}
	}
	var q []post
	switch op {
	case "on", "off":
		fans := []string{"supply", "extract"}
		if u.st.Bound {
			fans = []string{"bounded"}
		}
		for _, f := range fans {
			q = append(q, post{"/setSpeedIsOn", `{"value":` + strconv.FormatBool(op == "on") + `,"fanType":"` + f + `"}`})
		}
	case "preset":
		switch v {
		case "night", "boost":
			other := map[string]string{"night": "boost", "boost": "night"}[v]
			q = []post{sw(other, false), sw(v, true)}
		case "normal", "":
			q = []post{sw("night", false), sw("boost", false)}
		default:
			return errors.New("no preset \"" + v + "\"")
		}
	case "heater", "winter":
		q = []post{sw(op, v == "true")}
	default:
		return errors.New("no unit op \"" + op + "\"")
	}
	u.queue = append(u.queue, q...)
	return nil
}

var outBuf [16 << 10]byte

// Tool is one of its tools (nina_tool): its answer's text.
func (p *Plugin) Tool(name string, args []byte) (string, error) {
	switch name {
	case "nina_home_discover":
		p.takeRooms()
		b := append(outBuf[:0], `{"devices":[`...)
		n := 0
		for _, u := range p.units {
			if u.prefix == "" {
				continue
			}
			n++
			b = append(b, '{')
			b = field(field(field(field(b, "kind", "unit"), "name", u.label), "room", u.room), "prefix", u.prefix)
			b = append(b, '}', ',')
		}
		if b[len(b)-1] == ',' {
			b = b[:len(b)-1]
		}
		b = append(b, ']')
		b = field(b, "summary", strconv.Itoa(n)+" of "+strconv.Itoa(len(p.units))+" Prana units answer")
		b = p.worldHome(key(b, "home"))
		return string(append(b, '}')), nil
	case "nina_home_wire":
		return `{"device":true,"watch":true}`, nil
	case "nina_home_do":
		if err := p.do(args); err != nil {
			p.H.Log("her rules' command: " + err.Error())
			return `{"ok":false}`, nil
		}
		return `{"ok":true}`, nil
	case "prana_units":
		return p.words(), nil
	}
	return "", errors.New("no tool " + name)
}

// words: the units now, as read last.
func (p *Plugin) words() string {
	if len(p.units) == 0 {
		return "no Prana units yet (her Settings: Ventilation)"
	}
	var b strings.Builder
	for _, u := range p.units {
		name := u.label
		if name == "" {
			name = u.host
		}
		b.WriteString(name + " (" + u.room + "): ")
		if u.read.IsZero() || u.err != "" {
			b.WriteString("not answering\n")
			continue
		}
		s := u.st
		if s.supplyOn() || s.extractOn() {
			b.WriteString("running (supply " + strconv.Itoa(s.Supply/10) + ", extract " + strconv.Itoa(s.Extract/10) +
				" of " + strconv.Itoa(max(s.MaxSpeed/10, 1)) + ")")
		} else {
			b.WriteString("stopped")
		}
		b.WriteString(", " + s.Preset())
		if s.Heater {
			b.WriteString(", heater on")
		}
		if s.Winter {
			b.WriteString(", winter mode")
		}
		if s.HasOutside {
			b.WriteString(", outside " + string(tenths(nil, s.Outside)) + " °C")
		}
		b.WriteString(" (read " + ago(p.now.Sub(u.read)) + " ago)\n")
	}
	return strings.TrimSpace(b.String())
}

var roomsBuf [16 << 10]byte

// takeRooms keeps her home's rooms (her home facility's "rooms"), for its card's choice of a unit's room (rooms.json).
func (p *Plugin) takeRooms() {
	n, err := p.H.Home("rooms", roomsBuf[:])
	if err != nil || n == 0 {
		return
	}
	doc := roomsBuf[:n]
	var rs []string
	for i := range count(p.H, doc, "") {
		if r := str(p.H, doc, strconv.Itoa(i)+".name"); r != "" && !slices.Contains(rs, r) {
			rs = append(rs, r)
		}
	}
	if len(rs) == 0 {
		return
	}
	slices.Sort(rs)
	p.rooms = rs
	b := append(fileBuf[:0], '[')
	for i, r := range rs {
		if i > 0 {
			b = append(b, ',')
		}
		b = jstr(b, r)
	}
	if err := p.H.DataSet("rooms.json", append(b, ']')); err != nil {
		p.H.Log("rooms.json: " + err.Error())
	}
}

// save writes its units (units.json: the process's file, each unit's name besides).
func (p *Plugin) save() {
	b := append(fileBuf[:0], '[')
	for _, u := range p.units {
		if u.adding {
			continue
		}
		if b[len(b)-1] != '[' {
			b = append(b, ',')
		}
		b = append(field(field(field(append(b, '{'), "host", u.host), "room", u.room), "label", u.label), '}')
	}
	if err := p.H.DataSet("units.json", append(b, ']')); err != nil {
		p.H.Log("units.json: " + err.Error())
	}
}

var cardBuf [16 << 10]byte

// tellCard: its state to its card (prana_state).
func (p *Plugin) tellCard() {
	b := append(cardBuf[:0], `{"kind":"prana_state","data":{"units":[`...)
	for i, u := range p.units {
		if i > 0 {
			b = append(b, ',')
		}
		b = field(field(field(append(b, '{'), "host", u.host), "room", u.room), "label", u.label)
		if u.read.IsZero() || u.err != "" {
			b = flag(b, "answering", false)
		} else {
			s := u.st
			b = field(flag(b, "on", s.supplyOn() || s.extractOn()), "preset", s.Preset())
			b = inum(b, "speed", max(s.Supply, s.Extract))
			if s.HasOutside {
				b = tenths(key(b, "outside"), s.Outside)
			}
		}
		b = append(b, '}')
	}
	b = append(append(b, ']'), `,"rooms":[`...)
	for i, r := range p.rooms {
		if i > 0 {
			b = append(b, ',')
		}
		b = jstr(b, r)
	}
	b = append(append(b, ']'), `,"found":[`...)
	for i, f := range p.found {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(field(field(field(append(b, '{'), "host", f.host), "label", f.label), "name", f.name), '}')
	}
	b = flag(append(b, ']'), "scanning", p.scanning)
	b = field(b, "note", p.note)
	if p.link.link == "unset" { // not set up: its card says so in the words Nina is told
		b = field(field(field(b, "link", p.link.link), "link_why", p.link.why), "link_fix", p.link.fix)
	}
	if err := p.H.Tell("plugin_event", append(b, '}', '}')); err != nil {
		p.H.Log("its card: " + err.Error())
	}
}

// UI is its card's call (nina_ui): its answer, and its state as the event prana_state.
func (p *Plugin) UI(method, path string, body []byte) (int, []byte) {
	h := strings.TrimSpace(str(p.H, body, "host"))
	room := strings.ToLower(strings.TrimSpace(str(p.H, body, "room")))
	fail := func(why string) (int, []byte) {
		p.note = why
		p.tellCard()
		return 400, jstr(append([]byte(nil), `{"error":`...), why)
	}
	switch path {
	case "/ui/state", "/ui/":
		p.note = ""
		p.takeRooms()
	case "/ui/add":
		if h == "" {
			return fail("its address on your Wi-Fi (192.168.1.130)")
		}
		for _, u := range p.units {
			if u.host == h {
				return fail(h + " is here already")
			}
		}
		p.units = append(p.units, &unit{host: h, room: room, adding: true})
		p.note = "asking " + h + "…"
	case "/ui/room":
		var found *unit
		for _, u := range p.units {
			if u.host == h {
				u.room, found = room, u
			}
		}
		if found == nil {
			return fail("no unit " + h)
		}
		p.save()
		p.note = "its room: in her home at her next start"
	case "/ui/scan": // look for units on the local network (scan.go); its tick follows the look
		p.scan(true)
	case "/ui/remove":
		p.units = slices.DeleteFunc(p.units, func(u *unit) bool { return u.host == h })
		p.save()
		p.note = h + " taken out: gone from her home at her next start"
		p.judge()
	default:
		return 404, []byte(`{"error":"no such route"}`)
	}
	p.tellCard()
	return 200, []byte("{}")
}
