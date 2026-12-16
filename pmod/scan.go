package pmod

import (
	"strconv"
	"strings"
	"time"
)

// Its units looked for on the local network (the maintainer, 2026-12-16: "we need a scan button"). A Prana unit
// announces itself over mDNS as _prana._tcp, its TXT label= the name the person gave it in Prana's app; a module has no
// multicast, so Nina's machine looks (her host facility's "scan TYPE", nina-live wasmplug/scan.go: on a phone, her
// app's look, its permission asked then). The card shows what was found, each with a room and Add; adding one is
// /ui/add, as by its address.

// scanType: how a Prana unit announces itself.
const scanType = "_prana._tcp"

// scanMax: the units a look gives the card at most.
const scanMax = 16

// found: a unit the look found.
type found struct {
	host  string // its address on the local network
	label string // its name in Prana's app
	name  string // its mDNS instance (its MAC address, in capitals)
}

var scanBuf [16 << 10]byte

// scan asks Nina's look (start: a new one, unless one goes on) and takes what it found; its card's note says how it
// goes.
func (p *Plugin) scan(start bool) {
	q := "scanned " + scanType
	if start {
		q = "scan " + scanType
	}
	p.scanAsk = p.now
	if p.scanAsk.IsZero() {
		p.scanAsk = time.Now()
	}
	n, err := p.H.Machine(q, scanBuf[:])
	if err != nil {
		p.scanning = false
		p.note = "this Nina cannot look for units (" + err.Error() + "): add one by its address"
		return
	}
	doc := scanBuf[:n]
	p.scanning = str(p.H, doc, "scanning") == "true"
	p.found = p.found[:0]
	for i := 0; i < count(p.H, doc, "found") && len(p.found) < scanMax; i++ {
		at := "found." + strconv.Itoa(i) + "."
		h := str(p.H, doc, at+"address")
		if h == "" {
			continue
		}
		p.found = append(p.found, found{host: h, label: strings.TrimSpace(str(p.H, doc, at+"txt.label")), name: str(p.H, doc, at+"name")})
	}
	switch why := str(p.H, doc, "error"); {
	case why != "":
		p.note = "the look did not work: " + why
	case p.scanning:
		p.note = "looking for Prana units on your Wi-Fi…"
	default:
		p.note = p.foundNote()
	}
}

// foundNote: what a finished look found, in words.
func (p *Plugin) foundNote() string {
	fresh := 0
	for _, f := range p.found {
		if !p.has(f.host) {
			fresh++
		}
	}
	switch {
	case len(p.found) == 0:
		return "no Prana unit answered on this network: is it on the same Wi-Fi? You can still add one by its address"
	case fresh == 0:
		return "found " + strconv.Itoa(len(p.found)) + ", all of them here already"
	case fresh == 1:
		return "found one new unit: give it its room and add it"
	}
	return "found " + strconv.Itoa(fresh) + " new units: give each its room and add it"
}

// has: a unit at that address is here already.
func (p *Plugin) has(host string) bool {
	for _, u := range p.units {
		if u.host == host {
			return true
		}
	}
	return false
}
