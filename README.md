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

Settings: `units`, e.g. `192.168.1.130=bedroom, 192.168.1.128=living room`.

Build: `CGO_ENABLED=0 go build -o bin/linux-amd64/nina-prana ./cmd/nina-prana`. Test: `go test ./...` (fake units).
