// Package batteries is the battery table (data/batteries.json) as the addon uses it: a
// case-insensitive model lookup with aliases, the per-chemistry levels, and the profile of one
// device - its power source, slots and the pack levels the detector compares with - from the
// table, a per-model override and a per-device override, in that order.
package batteries

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/hobbyquaker/ccu-addon-battery/data"
)

// Table is the parsed batteries.json.
type Table struct {
	Version     int                  `json:"version"`
	Updated     string               `json:"updated"`
	Types       map[string]Type      `json:"types"`
	Chemistries map[string]Chemistry `json:"chemistries"`
	Models      map[string]Model     `json:"models"`
	Presets     map[string]Preset    `json:"presets,omitempty"`

	index map[string]string // lower-case model or alias -> key in Models
}

// Type is one battery type a slot may name (AA, CR2032, ...).
type Type struct {
	IEC         string   `json:"iec,omitempty"`
	Names       []string `json:"names,omitempty"`
	NominalV    float64  `json:"nominal_v"`
	Chemistry   string   `json:"chemistry"`
	Replaceable *bool    `json:"replaceable,omitempty"`
}

// Chemistry holds the per-cell levels of the detection rules.
type Chemistry struct {
	Fresh float64 `json:"fresh"`
	Low   float64 `json:"low"`
	Step  float64 `json:"step"`
}

// Slot is count x type, optionally with another chemistry than the type's.
type Slot struct {
	Count       int    `json:"count"`
	Type        string `json:"type"`
	Chemistry   string `json:"chemistry,omitempty"`
	Replaceable *bool  `json:"replaceable,omitempty"`
}

// Voltage is the datapoint carrying the battery voltage and the device's own levels.
type Voltage struct {
	DP    string  `json:"dp"`
	Low   float64 `json:"low,omitempty"`
	Fresh float64 `json:"fresh,omitempty"`
}

// Model is one row of the table (the fields the addon uses; sources and notes stay in the file).
type Model struct {
	Power       string   `json:"power"`
	Family      string   `json:"family,omitempty"`
	Slots       []Slot   `json:"slots,omitempty"`
	Voltage     *Voltage `json:"voltage"`
	Outdoor     bool     `json:"outdoor,omitempty"`
	LowBatLimit float64  `json:"low_bat_limit,omitempty"`
	LifeYears   float64  `json:"life_years,omitempty"`
	Aliases     []string `json:"aliases,omitempty"`
	Confidence  string   `json:"confidence"`
	// Presets are the ids of the presets the editor offers for the model (the table stand).
	Presets []string `json:"presets,omitempty"`
}

// Preset is a named battery setup a row may offer: eQ-3's table stand feeds a 55 mm device from
// its own 2x AA instead of the device's 2x AAA, and the cells last twice as long.
type Preset struct {
	Name       map[string]string `json:"name"`
	Label      map[string]string `json:"label"`
	Holder     []string          `json:"holder,omitempty"`
	Power      string            `json:"power"`
	Slots      []Slot            `json:"slots"`
	LifeFactor float64           `json:"life_factor,omitempty"`
}

// Parse reads a table.
func Parse(b []byte) (*Table, error) {
	var t Table
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, err
	}
	if len(t.Models) == 0 {
		return nil, errors.New("batteries.json has no models")
	}
	t.index = map[string]string{}
	for k, m := range t.Models {
		t.index[strings.ToLower(k)] = k
		for _, a := range m.Aliases {
			if _, dup := t.index[strings.ToLower(a)]; !dup {
				t.index[strings.ToLower(a)] = k
			}
		}
	}
	return &t, nil
}

var shipped *Table

// Shipped is the table embedded in the binary.
func Shipped() *Table {
	if shipped == nil {
		t, err := Parse(data.Batteries)
		if err != nil {
			panic("the embedded batteries.json does not parse: " + err.Error())
		}
		shipped = t
	}
	return shipped
}

// PresetsFor lists the presets a model's row offers (nil without a row or without presets).
func (t *Table) PresetsFor(model string) []string {
	m, _, ok := t.Lookup(model)
	if !ok {
		return nil
	}
	return m.Presets
}

// Lookup finds a model by its TYPE, case-insensitively and through the aliases; the second
// result is the table's own spelling.
func (t *Table) Lookup(model string) (Model, string, bool) {
	k, ok := t.index[strings.ToLower(strings.TrimSpace(model))]
	if !ok {
		return Model{}, "", false
	}
	return t.Models[k], k, true
}

// TypeNames lists the slot types, sorted (for the type suggestions).
func (t *Table) TypeNames() []string {
	out := make([]string, 0, len(t.Types))
	for k := range t.Types {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Override changes what the table says, for one model (fixing the table locally until a release
// carries the fix) or one device (a remote in a desk stand, an eTRV on lithium cells, a slot of
// rechargeables). A zero field leaves the value below it alone.
type Override struct {
	// Preset names one of the table's presets: its power and slots replace the layer below's
	// (the chemistry, rechargeable and outdoor fields still apply on top).
	Preset       string `json:"preset,omitempty"`
	Power        string `json:"power,omitempty"`
	Slots        []Slot `json:"slots,omitempty"`
	Chemistry    string `json:"chemistry,omitempty"`
	Rechargeable *bool  `json:"rechargeable,omitempty"`
	Outdoor      *bool  `json:"outdoor,omitempty"`
	// Low is the user's own low level in volts (0: none): it wins over every other source - a
	// self-built device whose firmware has a limit of its own the interface does not tell.
	Low float64 `json:"low,omitempty"`
}

// The range an own low level may take: a single cell down to a 12 V lead pack.
const (
	OwnLowMin = 0.5
	OwnLowMax = 15.0
)

// Powers a profile may name. The table's six, plus external (the device reports an external
// supply) and unknown (no row).
var Powers = []string{"battery", "rechargeable", "battery-or-dc", "mains", "bus", "host", "external", "unknown"}

// Validate checks an override against the table's types and chemistries.
func (t *Table) Validate(o Override) error {
	if o.Power != "" && !contains(Powers, o.Power) {
		return fmt.Errorf("unknown power %q", o.Power)
	}
	if o.Preset != "" {
		if _, ok := t.Presets[o.Preset]; !ok {
			return fmt.Errorf("unknown preset %q", o.Preset)
		}
		if o.Power != "" || len(o.Slots) > 0 {
			return fmt.Errorf("preset %q brings its own power and slots", o.Preset)
		}
	}
	if o.Low != 0 && (math.IsNaN(o.Low) || o.Low < OwnLowMin || o.Low > OwnLowMax) {
		return fmt.Errorf("low %v is not %v-%v V", o.Low, OwnLowMin, OwnLowMax)
	}
	if o.Chemistry != "" {
		if _, ok := t.Chemistries[o.Chemistry]; !ok {
			return fmt.Errorf("unknown chemistry %q", o.Chemistry)
		}
	}
	for i, s := range o.Slots {
		if s.Count < 1 || s.Count > 12 {
			return fmt.Errorf("slot %d: count %d is not 1-12", i+1, s.Count)
		}
		if _, ok := t.Types[s.Type]; !ok {
			return fmt.Errorf("slot %d: unknown type %q", i+1, s.Type)
		}
		if s.Chemistry != "" {
			if _, ok := t.Chemistries[s.Chemistry]; !ok {
				return fmt.Errorf("slot %d: unknown chemistry %q", i+1, s.Chemistry)
			}
		}
	}
	return nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// Profile is what the addon knows about one device's power: where it came from, the slots and
// the pack levels the detector uses (0 when the device has no voltage to compare).
type Profile struct {
	// Source is table, override (a model or device override changed something), guess (no row:
	// the cell count guessed from the voltage), datapoints (no row: mains, the device declares
	// no low-battery flag) or none.
	Source     string  `json:"source"`
	Model      string  `json:"model,omitempty"` // the table's spelling
	Power      string  `json:"power"`
	Slots      []Slot  `json:"slots"`
	Fresh      float64 `json:"fresh,omitempty"`
	Low        float64 `json:"low,omitempty"`
	Step       float64 `json:"step,omitempty"`
	Outdoor    bool    `json:"outdoor,omitempty"`
	LifeYears  float64 `json:"life_years,omitempty"`
	Confidence string  `json:"confidence,omitempty"`
	// Auto: the power was detected automatically - a battery-or-dc device found on its power
	// supply by its voltage (Seen.OnSupply) is external.
	Auto bool `json:"auto,omitempty"`
	// TablePower is the table row's power, before the overrides ("" without a row): the device
	// page offers the power supply choice for battery-or-dc.
	TablePower string `json:"table_power,omitempty"`
	// Preset is the preset the slots come from ("" when none, or a layer above set its own slots).
	Preset string `json:"preset,omitempty"`
	// LowSource says where Low comes from ("" without a Low): user - the user's own low level
	// (Override.Low) -, device - the LOW_BAT_LIMIT set on
	// the device itself (Seen.LowBatLimit) -, override - the user's own slots or chemistry in the
	// addon, whose levels are count x per-cell -, or table - the table's LOW_BAT_LIMIT default of
	// the model, or count x per-cell of the slots' chemistry.
	LowSource string `json:"low_source,omitempty"`
	// LowTable is what the table would give for Low, when the device's own setting differs from
	// it (LowSource device; 0 otherwise).
	LowTable float64 `json:"low_table,omitempty"`
	// LowOverride is what the user's own slots or chemistry would give for Low, when the device's
	// own setting differs from it (LowSource device; 0 otherwise).
	LowOverride float64 `json:"low_override,omitempty"`
}

// Detects says whether the detector runs for the device at all: not for mains, bus, host or
// externally powered devices, nor for fixed cells.
func (p Profile) Detects() bool {
	switch p.Power {
	case "mains", "bus", "host", "external":
		return false
	}
	for _, s := range p.Slots {
		if s.Type == "fixed" {
			return false
		}
	}
	return true
}

// NoBatteryShare is the share of a pack's low level below which a reading is no battery's: a
// device stops working not far below its low level, so a reading under half of it is what it says
// while the battery is out or just back in - a self-built HB-Sec-RHS-3 reports 0-0.5 V with its
// low-battery flag until its first cyclic status message brings the new cell's voltage. The low
// level, not the fresh one: a model whose limit is far below its cells' (the HmIP-ASIR: 3x AA,
// 2.2 V) still reports its empty batteries as such.
const NoBatteryShare = 0.5

// NoBattery says whether v is a reading no battery of a pack with the levels gives: below half
// the low level (the fresh level when that is lower, or the low level is not known); false
// without a fresh level.
func NoBattery(v, fresh, low float64) bool {
	if fresh <= 0 {
		return false
	}
	base := fresh
	if low > 0 && low < base {
		base = low
	}
	return v < base*NoBatteryShare
}

// NoBattery says whether v is a reading no battery of the profile gives (NoBattery).
func (p Profile) NoBattery(v float64) bool { return NoBattery(v, p.Fresh, p.Low) }

// Seen is what the addon saw of a device itself, for a model the table lacks.
type Seen struct {
	// MaxV is the highest voltage seen (0: none).
	MaxV float64
	// NoLowBat: the device declares no low-battery flag (LOW_BAT, LOWBAT) - only a voltage. Every
	// HmIP battery device has LOW_BAT; a mains actuator (HmIP-BSM, HmIP-BS2, their ELV kits)
	// reports OPERATING_VOLTAGE without it.
	NoLowBat bool
	// OnSupply: a device that runs on batteries or a power supply unit (battery-or-dc) was found
	// on its supply by its voltage (SupplyMinV held, or OPERATING_VOLTAGE_STATUS OVERFLOW). It
	// makes such a profile external, unless an override named the power.
	OnSupply bool
	// LowBatLimit is the LOW_BAT_LIMIT set on the device (its MASTER paramset, read by the
	// recorder; 0: not known, or the device has none). It is the level at which the device
	// itself reports a low battery, so it wins over the table's default and over the level the
	// user's own slots or chemistry in the addon compute: those name the batteries, not a level.
	LowBatLimit float64
}

// SupplyMinV is the voltage from which a battery-or-dc device is on its power supply: above what
// its cells can give (3x C alkaline, the HmIP-MP3P, fresh at most ~4.8 V), below its 5 V supply.
const SupplyMinV = 4.9

// The voltages a guess of 1 to 3 alkaline cells accepts: a reading outside is no battery pack
// (a supply, a meter's mains reading, a fault) and guesses nothing.
const (
	guessMinV = 0.8
	guessMaxV = 5.0
)

// Resolve builds the profile of a device of model from the table and the overrides (model, then
// device; either may be nil). maxV, when > 0, is the highest voltage seen on the device: for a
// model without a row it guesses the cell count (1 to 3 cells of alkaline), so the detector has
// levels at all.
func (t *Table) Resolve(model string, modelOv, devOv *Override, maxV float64) Profile {
	return t.ResolveSeen(model, modelOv, devOv, Seen{MaxV: maxV})
}

// ResolveSeen is Resolve with what was seen of the device. For a model without a row: a device
// that declares no low-battery flag is mains by its datapoints (source "datapoints"); otherwise a
// voltage of a plausible battery pack (0.8-5.0 V) guesses the cell count (source "guess"), and
// anything else stays unknown.
func (t *Table) ResolveSeen(model string, modelOv, devOv *Override, seen Seen) Profile {
	maxV := seen.MaxV
	p := Profile{Source: "none", Power: "unknown", Slots: []Slot{}}
	var lowLimit, fresh, rowNominal float64
	if m, key, ok := t.Lookup(model); ok {
		p.Source, p.Model, p.Power, p.Outdoor, p.LifeYears, p.Confidence = "table", key, m.Power, m.Outdoor, m.LifeYears, m.Confidence
		p.TablePower = m.Power
		p.Slots = append(p.Slots, m.Slots...)
		if m.Voltage != nil {
			lowLimit, fresh = m.Voltage.Low, m.Voltage.Fresh
		}
		if lowLimit == 0 {
			lowLimit = m.LowBatLimit
		}
		rowNominal = t.nominal(m.Slots)
	}
	changed := false
	// presetFit: a preset whose pack has the row's voltage (2x AA for 2x AAA) keeps the device's
	// own levels (LOW_BAT_LIMIT, the row's fresh level), unless a layer changed slots or chemistry
	presetFit := false
	// levels: a layer changed what the pack levels are computed from (slots, chemistry, a preset
	// of another voltage) - the device's limits were for its own cells, so they no longer apply
	levels := false
	lifeFactor := 1.0
	ownLow := 0.0 // the user's own low level: the device's override over the model's
	for _, o := range []*Override{modelOv, devOv} {
		if o == nil {
			continue
		}
		if o.Low > 0 {
			ownLow, changed = round2(o.Low), true
		}
		if pr, ok := t.Presets[o.Preset]; ok {
			p.Power, p.Slots, p.Preset, changed = pr.Power, append([]Slot{}, pr.Slots...), o.Preset, true
			lifeFactor = 1
			if pr.LifeFactor > 0 {
				lifeFactor = pr.LifeFactor
			}
			presetFit = rowNominal > 0 && math.Abs(t.nominal(pr.Slots)-rowNominal) < 1e-9
			levels = !presetFit
			if !presetFit {
				fresh = 0
			}
		}
		if o.Power != "" {
			p.Power, changed = o.Power, true
		}
		if len(o.Slots) > 0 {
			p.Slots, changed = append([]Slot{}, o.Slots...), true
			p.Preset, lifeFactor, presetFit, levels = "", 1, false, true
			fresh = 0 // the row's own fresh level was for its own slots
		}
		chem := o.Chemistry
		if chem == "" && o.Rechargeable != nil && *o.Rechargeable {
			chem = "nimh"
		}
		if chem != "" {
			for i := range p.Slots {
				p.Slots[i].Chemistry = chem
			}
			fresh, changed, presetFit, levels = 0, true, false, true
		}
		if o.Outdoor != nil {
			p.Outdoor, changed = *o.Outdoor, true
		}
	}
	if p.Preset != "" && p.LifeYears > 0 {
		p.LifeYears = round2(p.LifeYears * lifeFactor)
	}
	if changed {
		p.Source = "override"
		if p.Power == "unknown" && len(p.Slots) > 0 {
			p.Power = "battery"
		}
	}
	if p.Power == "battery-or-dc" && seen.OnSupply {
		p.Power, p.Auto = "external", true
	}
	if p.Source == "none" && seen.NoLowBat {
		p.Source, p.Power, p.Confidence = "datapoints", "mains", "assumed"
	}
	if p.Source == "none" && maxV >= guessMinV && maxV <= guessMaxV {
		cells := 1
		switch {
		case maxV > 3.6:
			cells = 3
		case maxV > 1.8:
			cells = 2
		}
		p.Source, p.Power, p.Slots = "guess", "battery", []Slot{{Count: cells, Type: "AA"}}
	}
	// the pack levels: count x per-cell of each slot's chemistry
	var f, l, s float64
	for _, sl := range p.Slots {
		chem := sl.Chemistry
		if chem == "" {
			chem = t.Types[sl.Type].Chemistry
		}
		c, ok := t.Chemistries[chem]
		if !ok || sl.Type == "fixed" {
			continue
		}
		n := float64(sl.Count)
		f, l, s = f+n*c.Fresh, l+n*c.Low, s+n*c.Step
	}
	if f > 0 {
		p.Fresh, p.Low, p.Step = round2(f), round2(l), round2(s)
		if fresh > 0 {
			p.Fresh = fresh
		}
		// the low level: the LOW_BAT_LIMIT set on the device > the user's own slots or chemistry
		// (count x per-cell) > the table's default for the model > count x per-cell. The device's
		// setting is where the device itself reports a low battery; an override names the
		// batteries, and the level computed from them must not hide that setting.
		if levels {
			p.LowSource = "override"
		} else {
			p.LowSource = "table"
			if lowLimit > 0 {
				p.Low = lowLimit
			}
		}
		if seen.LowBatLimit > 0 {
			if math.Abs(seen.LowBatLimit-p.Low) > 1e-9 {
				if levels {
					p.LowOverride = p.Low
				} else {
					p.LowTable = p.Low
				}
			}
			p.Low, p.LowSource = round2(seen.LowBatLimit), "device"
		}
		if p.Outdoor {
			p.Step = round2(p.Step + 0.1)
		}
	}
	if ownLow > 0 {
		// the user's own low level wins over everything; the device's setting is not shown beside it
		p.Low, p.LowSource, p.LowTable, p.LowOverride = ownLow, "user", 0, 0
	}
	return p
}

// nominal is the pack's nominal voltage: count x the type's.
func (t *Table) nominal(slots []Slot) float64 {
	var v float64
	for _, s := range slots {
		v += float64(s.Count) * t.Types[s.Type].NominalV
	}
	return v
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

// Describe renders slots as "2× AAA", "1× CR2032 + 2× AA".
func Describe(slots []Slot) string {
	var parts []string
	for _, s := range slots {
		x := fmt.Sprintf("%d× %s", s.Count, s.Type)
		if s.Chemistry != "" {
			x += " (" + s.Chemistry + ")"
		}
		parts = append(parts, x)
	}
	return strings.Join(parts, " + ")
}
