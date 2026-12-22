// Package domain turns meter readings into energy, cost and peak load by line
// and shift.
package domain

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/store"
)

// Slot is the length of the smallest piece of time in every calculation.
// Shift times and price times must start on a slot.
const Slot = 15 * time.Minute

const dayFormat = "2006-01-02"

// Line is a production line or area that has its own energy account.
type Line struct {
	store.Meta
	Code string `json:"code"`
	Name string `json:"name"`
	Unit string `json:"unit"` // unit of the output, such as "pcs" or "t"
	// StandbyKW is the load that is accepted while no shift works. Zero means
	// that the line is not watched.
	StandbyKW float64 `json:"standby_kw"`
	Active    bool    `json:"active"`
}

// Label is the code with the name.
func (l Line) Label() string { return strings.TrimSpace(l.Code + " " + l.Name) }

// Kinds of meters.
const (
	KindMain   = "main"   // measures what the factory buys
	KindLine   = "line"   // measures one line or a part of it
	KindShared = "shared" // compressors, cooling, light: used by several lines
)

// Ways a meter reports.
const (
	TypeRegister = "register" // a counter that only goes up
	TypeInterval = "interval" // energy of a stretch of time, such as pulses
)

// Meter is an electricity meter.
type Meter struct {
	store.Meta
	Code   string `json:"code"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	LineID int64  `json:"line_id"`
	Type   string `json:"type"`
	// Factor turns one step of the register into kWh, for example the current
	// transformer ratio 200/5 = 40.
	Factor float64 `json:"factor"`
	// Rollover is the count at which the register starts again at zero: a
	// register with six digits has 1000000. Zero means that it never does.
	Rollover float64 `json:"rollover"`
	// MaxKW is more than this supply can ever draw. Readings that would need
	// more are refused as typing errors.
	MaxKW float64 `json:"max_kw"`
	// SilenceMin is the longest normal time between readings. Zero: not watched.
	SilenceMin int64 `json:"silence_min"`
	Active     bool  `json:"active"`
}

// Label is the code with the name.
func (m Meter) Label() string { return strings.TrimSpace(m.Code + " " + m.Name) }

// KindText names what the meter measures.
func (m Meter) KindText() string { return KindLabel(m.Kind) }

// KindLabel names a kind for people.
func KindLabel(kind string) string {
	switch kind {
	case KindMain:
		return "Main supply"
	case KindLine:
		return "Line"
	case KindShared:
		return "Shared services"
	}
	return kind
}

// Mark is one reading. The energy between two marks is
//
//	(V - previous V + R) x F
type Mark struct {
	T     int64   `json:"t"`           // Unix seconds
	V     float64 `json:"v"`           // register value
	F     float64 `json:"f"`           // factor in force
	R     float64 `json:"r,omitempty"` // rollover count added
	Start bool    `json:"s,omitempty"` // first value of a register: no energy before it
	By    string  `json:"b,omitempty"` // empty for readings from the API
	Note  string  `json:"n,omitempty"`
}

// At is the time of the reading.
func (m Mark) At() time.Time { return time.Unix(m.T, 0).UTC() }

// MeterDay holds the readings of one meter on one UTC day, in time order.
type MeterDay struct {
	store.Meta
	MeterID int64  `json:"meter_id"`
	Day     string `json:"day"`
	Marks   []Mark `json:"marks"`
}

// Shift is a working time that repeats on some weekdays.
type Shift struct {
	store.Meta
	Name   string `json:"name"`
	Start  int    `json:"start"`  // minute of the day
	Length int    `json:"length"` // minutes; may pass midnight
	Days   int    `json:"days"`   // bit 0 = Sunday, by the day on which it starts
	From   string `json:"from"`   // first day, empty for always
	Until  string `json:"until"`  // last day, empty for no end
}

// Works reports whether the shift starts on a weekday.
func (s Shift) Works(d time.Weekday) bool { return s.Days&(1<<uint(d)) != 0 }

// Hours is the time of the shift for people.
func (s Shift) Hours() string {
	return clockText(s.Start) + " to " + clockText((s.Start+s.Length)%1440)
}

// DayText lists the weekdays.
func (s Shift) DayText() string { return dayText(s.Days) }

func (s Shift) inForce(day string) bool {
	return (s.From == "" || day >= s.From) && (s.Until == "" || day <= s.Until)
}

// Tariff is a price list that starts on a day and lasts until the next one.
type Tariff struct {
	store.Meta
	Name      string  `json:"name"`
	From      string  `json:"from"`
	Price     float64 `json:"price"`      // per kWh, when no band applies
	PeakPrice float64 `json:"peak_price"` // per kW of the highest demand in a month
	CO2       float64 `json:"co2"`        // kg per kWh
}

// Band is a time of the week with its own price.
type Band struct {
	store.Meta
	TariffID int64   `json:"tariff_id"`
	Name     string  `json:"name"`
	Start    int     `json:"start"`
	Length   int     `json:"length"`
	Days     int     `json:"days"`
	Price    float64 `json:"price"`
}

// Hours is the time of the band for people.
func (b Band) Hours() string {
	return clockText(b.Start) + " to " + clockText((b.Start+b.Length)%1440)
}

// DayText lists the weekdays.
func (b Band) DayText() string { return dayText(b.Days) }

// Output is what a line made in one shift.
type Output struct {
	store.Meta
	LineID  int64   `json:"line_id"`
	ShiftID int64   `json:"shift_id"`
	Day     string  `json:"day"` // factory day
	Qty     float64 `json:"qty"`
	By      string  `json:"by"`
}

// Baseline is the normal energy use of a line: Base + Slope x output for one
// shift, found by least squares.
type Baseline struct {
	store.Meta
	LineID int64   `json:"line_id"`
	From   string  `json:"from"`
	To     string  `json:"to"`
	Base   float64 `json:"base"`
	Slope  float64 `json:"slope"`
	R2     float64 `json:"r2"`
	Points int     `json:"points"`
	By     string  `json:"by"`
}

// Expected is the normal energy for an output.
func (b Baseline) Expected(qty float64) float64 { return b.Base + b.Slope*qty }

// States of a saving measure.
const (
	Idea     = "idea"
	Approved = "approved"
	Done     = "done"
	Checked  = "checked"
	Rejected = "rejected"
)

// MeasureStates in their normal order.
var MeasureStates = []string{Idea, Approved, Done, Checked, Rejected}

// MeasureLabel names a state for people.
func MeasureLabel(state string) string {
	switch state {
	case Idea:
		return "Idea"
	case Approved:
		return "Approved"
	case Done:
		return "Done, saving not measured"
	case Checked:
		return "Saving measured"
	case Rejected:
		return "Rejected"
	}
	return state
}

// Measure is one action that should save energy.
type Measure struct {
	store.Meta
	Title    string    `json:"title"`
	LineID   int64     `json:"line_id"` // zero for the whole site
	Owner    string    `json:"owner"`
	Due      string    `json:"due"`
	SaveKWh  float64   `json:"save_kwh"` // expected in a year
	Cost     float64   `json:"cost"`
	Note     string    `json:"note"`
	State    string    `json:"state"`
	DoneAt   time.Time `json:"done_at"`
	Measured float64   `json:"measured"` // kWh in a year, found afterwards
	Method   string    `json:"method"`   // how the saving was measured
}

// StateText names the state.
func (m Measure) StateText() string { return MeasureLabel(m.State) }

// Late reports whether an open measure is past its date.
func (m Measure) Late() bool {
	return (m.State == Idea || m.State == Approved) && m.Due != "" && m.Due < time.Now().Format(dayFormat)
}

// Yearly is the measured saving, or the expected one before it was measured.
func (m Measure) Yearly() float64 {
	if m.State == Checked {
		return m.Measured
	}
	return m.SaveKWh
}

// Settings are the rules for the whole site.
type Settings struct {
	store.Meta
	Site     string  `json:"site"`
	Currency string  `json:"currency"`
	DayStart int     `json:"day_start"` // minute at which the factory day begins
	LimitKW  float64 `json:"limit_kw"`  // demand agreed with the supplier, 0 = none
	WarnPct  float64 `json:"warn_pct"`
	// DemandMin is the time over which the supplier averages the demand.
	DemandMin int64 `json:"demand_min"`
	// FineMin is the longest time between two readings that still shows when
	// the energy was used. Longer ones are spread evenly.
	FineMin int64 `json:"fine_min"`
}

func defaults() Settings {
	return Settings{Currency: "EUR", DayStart: 360, WarnPct: 90, DemandMin: 15, FineMin: 30}
}

func same(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }

func clockText(minute int) string { return fmt.Sprintf("%02d:%02d", minute/60, minute%60) }

// ClockText writes a minute of the day as 06:00.
func ClockText(minute int) string { return clockText(minute) }

// ParseClock reads 06:00 as a minute of the day.
func ParseClock(s string) (int, bool) {
	h, m, ok := strings.Cut(strings.TrimSpace(s), ":")
	hour, err1 := strconv.Atoi(h)
	minute, err2 := strconv.Atoi(m)
	if !ok || len(m) != 2 || err1 != nil || err2 != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, false
	}
	return hour*60 + minute, true
}

// Weekdays in the order of a working week.
var Weekdays = []time.Weekday{1, 2, 3, 4, 5, 6, 0}

func dayText(days int) string {
	switch days {
	case 127:
		return "every day"
	case 62:
		return "Mon to Fri"
	case 126:
		return "Mon to Sat"
	}
	var out []string
	for _, d := range Weekdays {
		if days&(1<<uint(d)) != 0 {
			out = append(out, d.String()[:3])
		}
	}
	return strings.Join(out, ", ")
}
