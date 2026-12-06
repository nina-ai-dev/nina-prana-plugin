// Package prana speaks to a Prana recuperator over its local HTTP API (the vendor's own, as Home Assistant's prana
// integration and prana-api-client 0.12 do): port 80 on the unit's Wi-Fi address, no account and no password.
//
//	GET  /info         {manufactureId, fwVersion, pranaModel, label}
//	GET  /getState     {supply, extract, bounded: {speed, is_on, max_speed}, bound, heater, auto, auto_plus, night,
//	                    boost, winter, brightness, inside_temperature, outside_temperature (tenths of °C), humidity, co2}
//	POST /setSpeedIsOn {value, fanType}       a fan on or off (supply, extract; bounded when they are bound)
//	POST /setSwitch    {switchType, value}    night, boost, heater, winter, auto, auto_plus, bound
//	POST /setSpeed     {speed, fanType}       speed in tenths of a step (10 = step 1)
package prana

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Client is one unit.
type Client struct {
	Host string // its address on the local network (192.168.1.130)
	HTTP *http.Client
}

// Info is what the unit says of itself.
type Info struct {
	ID       string `json:"manufactureId"`
	Firmware int    `json:"fwVersion"`
	Model    int    `json:"pranaModel"`
	Label    string `json:"label"`
}

// Fan is one fan's state.
type Fan struct {
	Speed    int  `json:"speed"`
	On       bool `json:"is_on"`
	MaxSpeed int  `json:"max_speed"`
}

// State is the unit now.
type State struct {
	Supply   Fan  `json:"supply"`
	Extract  Fan  `json:"extract"`
	Bounded  Fan  `json:"bounded"`
	Bound    bool `json:"bound"`
	Heater   bool `json:"heater"`
	Auto     bool `json:"auto"`
	AutoPlus bool `json:"auto_plus"`
	Night    bool `json:"night"`
	Boost    bool `json:"boost"`
	Winter   bool `json:"winter"`
	// tenths of °C, as the unit gives them (nil: no such sensor)
	Outside *int `json:"outside_temperature"`
	Inside  *int `json:"inside_temperature"`
}

// SupplyOn, ExtractOn: each fan running (both the bounded pair's when they are bound).
func (s State) SupplyOn() bool {
	if s.Bound {
		return s.Bounded.On
	}
	return s.Supply.On
}
func (s State) ExtractOn() bool {
	if s.Bound {
		return s.Bounded.On
	}
	return s.Extract.On
}

// Preset: night, boost, or normal (as Home Assistant's fan preset).
func (s State) Preset() string {
	switch {
	case s.Night:
		return "night"
	case s.Boost:
		return "boost"
	}
	return "normal"
}

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 8 * time.Second}
}

func (c *Client) url(path string) string {
	h := strings.TrimSpace(c.Host)
	if !strings.Contains(h, "://") {
		h = "http://" + h
	}
	return strings.TrimRight(h, "/") + path
}

func (c *Client) get(ctx context.Context, path string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url(path), nil)
	if err != nil {
		return err
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return fmt.Errorf("prana %s: %w", c.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("prana %s%s: %s", c.Host, path, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

func (c *Client) post(ctx context.Context, path string, body map[string]any) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url(path), bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client().Do(req)
	if err != nil {
		return fmt.Errorf("prana %s: %w", c.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("prana %s%s: %s", c.Host, path, resp.Status)
	}
	return nil
}

// Info reads what the unit says of itself.
func (c *Client) Info(ctx context.Context) (Info, error) {
	var i Info
	err := c.get(ctx, "/info", &i)
	i.Label = strings.TrimSpace(i.Label)
	return i, err
}

// State reads the unit now.
func (c *Client) State(ctx context.Context) (State, error) {
	var s State
	return s, c.get(ctx, "/getState", &s)
}

// Power turns both fans on or off (the bounded pair when they are bound).
func (c *Client) Power(ctx context.Context, on bool) error {
	s, err := c.State(ctx)
	if err != nil {
		return err
	}
	fans := []string{"supply", "extract"}
	if s.Bound {
		fans = []string{"bounded"}
	}
	for _, f := range fans {
		if err := c.post(ctx, "/setSpeedIsOn", map[string]any{"value": on, "fanType": f}); err != nil {
			return err
		}
	}
	return nil
}

// Switch sets one of the unit's switches: night, boost, heater, winter (auto, auto_plus, bound).
func (c *Client) Switch(ctx context.Context, name string, on bool) error {
	switch name {
	case "night", "boost", "heater", "winter", "auto", "auto_plus", "bound":
	default:
		return fmt.Errorf("prana: no switch %q", name)
	}
	return c.post(ctx, "/setSwitch", map[string]any{"switchType": name, "value": on})
}

// Preset: night or boost on (the other off), or normal (both off).
func (c *Client) Preset(ctx context.Context, p string) error {
	switch p {
	case "night", "boost":
		other := map[string]string{"night": "boost", "boost": "night"}[p]
		if err := c.Switch(ctx, other, false); err != nil {
			return err
		}
		return c.Switch(ctx, p, true)
	case "normal", "":
		if err := c.Switch(ctx, "night", false); err != nil {
			return err
		}
		return c.Switch(ctx, "boost", false)
	}
	return fmt.Errorf("prana: no preset %q", p)
}
