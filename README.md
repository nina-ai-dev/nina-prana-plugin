# nina-prana-plugin

The person's Prana recuperators for Nina, over the unit's own local HTTP API (port 80 on its Wi-Fi address; no
account, no password), the API Home Assistant's `prana` integration uses (`prana-api-client`).

- One of Nina's home providers (`process: home: true`): each unit in its settings joins her home's map as a
  ventilation unit (`kind: unit`, prefix `prana_<label>`), in the room given.
- Her air rules' commands (`nina_home_do`: `on`, `off`, `preset` night/boost/normal, `heater`, `winter`) become the
  unit's `setSpeedIsOn` / `setSwitch` calls.
- Its readings go to her world every 10 s (when they change): `fan.<prefix>_supply_fan`, `fan.<prefix>_extract_fan`
  (with `preset_mode`), `switch.<prefix>_heater`, `switch.<prefix>_winter`, `sensor.<prefix>_outside_temperature`.
- `prana_units`: the units now, read only, for her tasks.

Settings: `units`, e.g. `192.168.1.130=bedroom, 192.168.1.128=living room`. Its card adds a unit by its address, or
finds them: "Look for units on your Wi-Fi" asks Nina's look for `_prana._tcp` (nina-live `wasmplug/scan.go`, her host
facility's `scan`: a desktop or Pi asks mDNS, a phone's app asks Android, its permission asked then); each unit found
comes with its name in Prana's app (its TXT `label`), and the person gives it its room and adds it. A Nina without the
look says so on the card, and adding by address stays.

Build: `CGO_ENABLED=0 go build -o bin/linux-amd64/nina-prana ./cmd/nina-prana`. Test: `go test ./...` (fake units).

## Its own self-check

The module tells Nina the state of its link (`tell("plugin_health")`, nina-live `wasmplug/ABI.md` and
`docs/design/plugin-health.md`), when it changes and once after its start. It has no account: its link is its units
on the person's network.

| link | when | what the person can do |
|---|---|---|
| `well` | a unit answered its last read | |
| `unset` | it has no unit: none added yet, or the last one taken out on its card. Not set up: nothing failed, the person is told nothing, its card says "not set up yet" | add a unit by its address on her Settings, Ventilation |
| `unreachable` | none of its units is found on the network, each named with its room and address ("its unit "Living Room 1" (living room, at 192.168.1.128) was not found on the network"). A unit is not found after three reads in a row without an answer (half a minute) | check that the unit has power and is on the Wi-Fi; a changed address is given on her Settings, Ventilation |

One unit of several not answering leaves the link well: her world puts every device of an unwell plugin down, the
ones that work too. That unit's absence is its own entities' state (`unavailable`), as before. A Nina from before
the value `unset` (she refuses it) is told nothing of a plugin not set up, asked once, and no other value in its
place. Tests: `pmod/health_test.go`.
