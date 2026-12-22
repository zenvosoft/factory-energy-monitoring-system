package domain

import (
	"math"
	"sort"
	"time"

	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/fault"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/store"
)

// turn is one occurrence of a shift.
type turn struct {
	shift      Shift
	day        string // factory day
	start, end time.Time
}

// calendar finds the shift and the factory day of a moment.
type calendar struct {
	turns    []turn // by start, never overlapping
	dayStart int
}

func midnight(t time.Time) time.Time {
	t = t.Local()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
}

// newCalendar lists the shifts that touch [from, to), with a day to spare on
// both sides.
func newCalendar(shifts []Shift, rules Settings, from, to time.Time) calendar {
	c := calendar{dayStart: rules.DayStart}
	for d := midnight(from).AddDate(0, 0, -2); d.Before(to.AddDate(0, 0, 2)); d = d.AddDate(0, 0, 1) {
		for _, s := range shifts {
			if !s.Works(d.Weekday()) || !s.inForce(d.Format(dayFormat)) {
				continue
			}
			// time.Date gives the right wall clock when the clocks change.
			start := time.Date(d.Year(), d.Month(), d.Day(), 0, s.Start, 0, 0, time.Local)
			end := time.Date(d.Year(), d.Month(), d.Day(), 0, s.Start+s.Length, 0, 0, time.Local)
			c.turns = append(c.turns, turn{s, c.factoryDay(start), start, end})
		}
	}
	sort.Slice(c.turns, func(i, j int) bool { return c.turns[i].start.Before(c.turns[j].start) })
	return c
}

// factoryDay is the date on which the factory day of t began.
func (c calendar) factoryDay(t time.Time) string {
	t = t.Local()
	if t.Hour()*60+t.Minute() < c.dayStart {
		t = midnight(t).AddDate(0, 0, -1)
	}
	return t.Format(dayFormat)
}

// at returns the factory day and the shift of a moment. A shift belongs as a
// whole to the factory day on which it starts. The ID is zero outside shifts.
func (c calendar) at(t time.Time) (day string, shiftID int64) {
	i := sort.Search(len(c.turns), func(i int) bool { return c.turns[i].start.After(t) })
	if i > 0 && t.Before(c.turns[i-1].end) {
		return c.turns[i-1].day, c.turns[i-1].shift.ID
	}
	return c.factoryDay(t), 0
}

// dayBounds are the start and end of a factory day without shifts.
func dayBounds(day time.Time, rules Settings) (time.Time, time.Time) {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, rules.DayStart, 0, 0, time.Local),
		time.Date(day.Year(), day.Month(), day.Day()+1, 0, rules.DayStart, 0, 0, time.Local)
}

// prices finds the price of a moment.
type prices struct {
	tariffs []Tariff // by first day
	bands   map[int64][]Band
}

func (s *Service) prices(tx *store.Tx) prices {
	p := prices{tariffs: s.tariffs.List(tx, nil), bands: map[int64][]Band{}}
	sort.Slice(p.tariffs, func(i, j int) bool { return p.tariffs[i].From < p.tariffs[j].From })
	for _, b := range s.bands.List(tx, nil) {
		p.bands[b.TariffID] = append(p.bands[b.TariffID], b)
	}
	return p
}

func (p prices) tariff(day string) (Tariff, bool) {
	i := sort.Search(len(p.tariffs), func(i int) bool { return p.tariffs[i].From > day })
	if i == 0 {
		return Tariff{}, false
	}
	return p.tariffs[i-1], true
}

// at returns the price per kWh, the name of the price time and the CO2 factor.
// ok is false before the first tariff.
func (p prices) at(t time.Time) (price float64, band string, co2 float64, ok bool) {
	t = t.Local()
	v, ok := p.tariff(t.Format(dayFormat))
	if !ok {
		return 0, "", 0, false
	}
	minute := t.Hour()*60 + t.Minute()
	for _, b := range p.bands[v.ID] {
		today := b.Days&(1<<uint(t.Weekday())) != 0 && minute >= b.Start && minute < b.Start+b.Length
		yesterday := b.Days&(1<<uint((t.Weekday()+6)%7)) != 0 && minute+1440 < b.Start+b.Length
		if today || yesterday {
			return b.Price, b.Name, v.CO2, true
		}
	}
	return v.Price, "Other times", v.CO2, true
}

// Use is the energy of some meters in some time.
//
//	cost         = sum of kWh x price in force at that time
//	mean load    = kWh / hours covered by readings
//	energy/unit  = kWh / output
type Use struct {
	KWh      float64
	Spread   float64 // part spread evenly between readings that lie far apart
	Cost     float64
	CO2      float64
	Unpriced float64       // kWh used before the first tariff
	Known    time.Duration // time covered by readings, summed over meters
	Time     time.Duration // time asked for, summed over meters
}

func (u *Use) add(o Use) {
	u.KWh += o.KWh
	u.Spread += o.Spread
	u.Cost += o.Cost
	u.CO2 += o.CO2
	u.Unpriced += o.Unpriced
	u.Known += o.Known
	u.Time += o.Time
}

// Coverage is the share of the time with readings, in percent.
func (u Use) Coverage() float64 { return ratio(float64(u.Known), float64(u.Time)) * 100 }

// Complete reports whether practically no time is missing.
func (u Use) Complete() bool { return u.Time > 0 && u.Coverage() >= 98 }

// SpreadShare is the share of energy whose exact time is not known.
func (u Use) SpreadShare() float64 { return ratio(u.Spread, u.KWh) * 100 }

// MeanPrice is the cost of one kWh.
func (u Use) MeanPrice() float64 { return ratio(u.Cost, u.KWh) }

// MeanKW is the average load while readings exist.
func (u Use) MeanKW() float64 { return ratio(u.KWh, u.Known.Hours()) }

func ratio(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return a / b
}

// use converts one slot into energy, cost and CO2. asked is the part of the
// slot that already happened.
func (p prices) use(l Load, at time.Time, asked time.Duration) (Use, string) {
	price, band, co2, ok := p.at(at)
	u := Use{KWh: l.KWh, Spread: l.Spread, Cost: l.KWh * price, CO2: l.KWh * co2, Known: l.Known, Time: asked}
	if !ok {
		u.Unpriced = l.KWh
	}
	return u, band
}

// elapsed is the part of a slot before now.
func elapsed(at, now time.Time) time.Duration { return max(0, min(Slot, now.Sub(at))) }

// Cell is one field of the report: a line in a shift.
type Cell struct {
	Use
	Qty    float64
	HasQty bool
}

// PerUnit is the energy for one unit of output.
func (c Cell) PerUnit() float64 { return ratio(c.KWh, c.Qty) }

// Row is a line, or a shared meter, of the report.
type Row struct {
	Label   string
	LineID  int64
	MeterID int64
	Unit    string
	Cells   []Cell // one per column
	Total   Cell
}

// Column is a shift, or the time outside all shifts.
type Column struct {
	ID    int64
	Label string
}

// Named is a use with a name.
type Named struct {
	Label string
	Use
}

// Report is the energy by line and shift for a range of factory days.
type Report struct {
	Columns []Column
	Lines   []Row
	Shared  []Row
	Sub     Row     // all lines and shared meters
	Main    Row     // supply meters
	Rest    float64 // main minus sub, kWh
	HasMain bool
	Days    []Named // main supply by day, or the sum of the other meters without one
	Bands   []Named // the same by price time
	Missing int     // shifts with energy but without output
	Unread  []string
}

// Total is the energy of the site: the main supply, or the sum of the other
// meters when there is no main meter.
func (r Report) Total() Use {
	if r.HasMain {
		return r.Main.Total.Use
	}
	return r.Sub.Total.Use
}

// Report calculates the energy of the factory days from and to, both included.
func (s *Service) Report(from, to time.Time, lineID int64) (Report, error) {
	var rep Report
	now := time.Now()
	err := s.db.View(func(tx *store.Tx) error {
		rules := s.rules(tx)
		first, last := from.Format(dayFormat), to.Format(dayFormat)
		start, end := midnight(from), midnight(to).AddDate(0, 0, 3)
		shifts := s.sortedShifts(tx)
		cal := newCalendar(shifts, rules, start, end)
		price := s.prices(tx)
		meters := s.sortedMeters(tx, func(m Meter) bool { return lineID == 0 || m.LineID == lineID })
		wanted := map[int64]bool{}
		for _, m := range meters {
			wanted[m.ID] = true
		}
		loads := s.loads(tx, start, end, time.Duration(rules.FineMin)*time.Minute, func(m Meter) bool { return wanted[m.ID] })

		// Look every slot up once for all meters.
		n := int(end.Sub(start) / Slot)
		type place struct {
			column int
			day    string
		}
		columns := map[int64]int{}
		places := make([]place, n)
		for i := range places {
			at := start.Add(time.Duration(i) * Slot)
			day, id := cal.at(at)
			if day < first || day > last || at.After(now) {
				places[i].column = -1
				continue
			}
			columns[id] = 0
			places[i] = place{int(id), day}
		}
		for _, x := range shifts {
			if _, used := columns[x.ID]; used {
				columns[x.ID] = len(rep.Columns)
				rep.Columns = append(rep.Columns, Column{x.ID, x.Name})
			}
		}
		if _, used := columns[0]; used || len(rep.Columns) == 0 {
			columns[0] = len(rep.Columns)
			rep.Columns = append(rep.Columns, Column{0, "Outside shifts"})
		}
		for i := range places {
			if places[i].column >= 0 {
				places[i].column = columns[int64(places[i].column)]
			}
		}

		newRow := func(label string) Row { return Row{Label: label, Cells: make([]Cell, len(rep.Columns))} }
		rep.Sub, rep.Main = newRow("Lines and shared services"), newRow("Main supply")
		days, bands := map[string]*Use{}, map[string]*Use{}
		byLine := map[int64]*Row{}
		type turnKey struct {
			line, shift int64
			day         string
		}
		used := map[turnKey]bool{}
		for _, m := range meters {
			if m.Kind != KindMain {
				continue
			}
			for _, l := range loads[m.ID] {
				rep.HasMain = rep.HasMain || l.Known > 0
			}
		}
		for _, m := range meters {
			row := newRow(m.Label())
			perDay := map[string]*Use{}
			perBand := map[string]*Use{}
			for i, l := range loads[m.ID] {
				p := places[i]
				if p.column < 0 || (!m.Active && l.Known == 0) {
					continue
				}
				at := start.Add(time.Duration(i) * Slot)
				u, band := price.use(l, at, elapsed(at, now))
				row.Cells[p.column].add(u)
				if perDay[p.day] == nil {
					perDay[p.day] = &Use{}
				}
				perDay[p.day].add(u)
				if u.KWh > 0 {
					if perBand[band] == nil {
						perBand[band] = &Use{}
					}
					perBand[band].add(u)
					if m.LineID != 0 && rep.Columns[p.column].ID != 0 {
						used[turnKey{m.LineID, rep.Columns[p.column].ID, p.day}] = true
					}
				}
			}
			for _, c := range row.Cells {
				row.Total.add(c.Use)
			}
			if row.Total.Known == 0 {
				if !m.Active {
					continue
				}
				rep.Unread = append(rep.Unread, m.Label())
			}
			merge := func(dst *Row) {
				for i, c := range row.Cells {
					dst.Cells[i].add(c.Use)
				}
				dst.Total.add(row.Total.Use)
			}
			switch m.Kind {
			case KindMain:
				merge(&rep.Main)
			case KindLine:
				merge(&rep.Sub)
				if byLine[m.LineID] == nil {
					r := newRow("")
					byLine[m.LineID] = &r
				}
				merge(byLine[m.LineID])
			default:
				merge(&rep.Sub)
				row.MeterID = m.ID
				rep.Shared = append(rep.Shared, row)
			}
			if rep.HasMain == (m.Kind == KindMain) {
				for k, u := range perDay {
					if days[k] == nil {
						days[k] = &Use{}
					}
					days[k].add(*u)
				}
				for k, u := range perBand {
					if bands[k] == nil {
						bands[k] = &Use{}
					}
					bands[k].add(*u)
				}
			}
		}
		column := map[int64]int{}
		for i, c := range rep.Columns {
			column[c.ID] = i
		}
		for _, o := range s.outputs.List(tx, func(o Output) bool { return o.Day >= first && o.Day <= last }) {
			r, i := byLine[o.LineID], 0
			if r == nil {
				continue
			}
			var known bool
			if i, known = column[o.ShiftID]; !known {
				continue
			}
			delete(used, turnKey{o.LineID, o.ShiftID, o.Day})
			r.Cells[i].Qty += o.Qty
			r.Cells[i].HasQty = true
			r.Total.Qty += o.Qty
			r.Total.HasQty = true
		}
		today, currentShift := cal.at(now)
		for k := range used {
			if k.day != today || k.shift != currentShift {
				rep.Missing++
			}
		}
		for _, l := range s.sortedLines(tx, false) {
			if r := byLine[l.ID]; r != nil {
				r.Label, r.LineID, r.Unit = l.Label(), l.ID, l.Unit
				rep.Lines = append(rep.Lines, *r)
			}
		}
		rep.Rest = rep.Main.Total.KWh - rep.Sub.Total.KWh
		rep.Days = named(days)
		for i := range rep.Days {
			d, _ := time.ParseInLocation(dayFormat, rep.Days[i].Label, time.Local)
			rep.Days[i].Label = d.Format("Mon 2 Jan")
		}
		rep.Bands = named(bands)
		return nil
	})
	return rep, err
}

func named(in map[string]*Use) []Named {
	out := make([]Named, 0, len(in))
	for k, u := range in {
		out = append(out, Named{k, *u})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}

// Curve is the load of some meters over one calendar day.
type Curve struct {
	Day   time.Time
	Slots []Load
	Use   Use
	Peak  float64
	Low   float64 // lowest slot, the base load of the day
	Count int     // slots with a load value
}

// KW is the mean load of slot i.
func (c Curve) KW(i int) float64 { return c.Slots[i].KWh / Slot.Hours() }

// Curve sums the meters of a line, one meter, or the main supply when both
// are zero.
func (s *Service) Curve(day time.Time, lineID, meterID int64) (Curve, error) {
	c := Curve{Day: midnight(day)}
	err := s.db.View(func(tx *store.Tx) error {
		rules := s.rules(tx)
		end := c.Day.AddDate(0, 0, 1)
		loads := s.loads(tx, c.Day, end, time.Duration(rules.FineMin)*time.Minute, func(m Meter) bool {
			switch {
			case meterID != 0:
				return m.ID == meterID
			case lineID != 0:
				return m.LineID == lineID
			}
			return m.Kind == KindMain
		})
		c.Slots = make([]Load, int(end.Sub(c.Day)/Slot))
		price := s.prices(tx)
		now := time.Now()
		complete := make([]int, len(c.Slots))
		for _, list := range loads {
			for i, l := range list {
				c.Slots[i].add(l)
				c.Slots[i].Known += l.Known
				if l.Fine == Slot {
					complete[i]++
				}
				at := c.Day.Add(time.Duration(i) * Slot)
				u, _ := price.use(l, at, elapsed(at, now))
				c.Use.add(u)
			}
		}
		for i := range c.Slots {
			// Peak and base load need the real time of every kWh.
			if len(loads) == 0 || complete[i] != len(loads) {
				continue
			}
			c.Slots[i].Fine = Slot
			kw := c.KW(i)
			if c.Count == 0 || kw < c.Low {
				c.Low = kw
			}
			c.Peak = max(c.Peak, kw)
			c.Count++
		}
		return nil
	})
	return c, err
}

// Peak is the demand of the main supply in one window of the supplier.
type Peak struct {
	At    time.Time
	KW    float64
	Shift string
	Parts []Part // who used it, highest first
}

// Part is the share of one line or shared meter in a peak.
type Part struct {
	Label string
	KW    float64
}

// PeakReport shows the highest demand of a month.
type PeakReport struct {
	Limit   float64
	Window  time.Duration
	Peaks   []Peak // highest first, at most one per hour
	Windows int    // measured windows
	Asked   int    // windows of the month up to now
	Over    int    // windows above the limit
	Tariff  Tariff
	HasMain bool
}

// Highest is the demand that sets the bill.
func (r PeakReport) Highest() float64 {
	if len(r.Peaks) == 0 {
		return 0
	}
	return r.Peaks[0].KW
}

// Charge is the price of the highest demand.
func (r PeakReport) Charge() float64 { return r.Highest() * r.Tariff.PeakPrice }

// Peaks finds the highest demand of the calendar month of day. Demand is the
// energy of a window divided by its length, for all main meters together.
// Windows without close readings of every main meter do not count.
func (s *Service) Peaks(day time.Time) (PeakReport, error) {
	var rep PeakReport
	now := time.Now()
	from := time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, time.Local)
	to := from.AddDate(0, 1, 0)
	err := s.db.View(func(tx *store.Tx) error {
		rules := s.rules(tx)
		rep.Limit, rep.Window = rules.LimitKW, time.Duration(rules.DemandMin)*time.Minute
		rep.Tariff, _ = s.prices(tx).tariff(to.AddDate(0, 0, -1).Format(dayFormat))
		meters := s.sortedMeters(tx, nil)
		loads := s.loads(tx, from, to, time.Duration(rules.FineMin)*time.Minute, func(Meter) bool { return true })
		per := int(rep.Window / Slot)
		cal := newCalendar(s.shifts.List(tx, nil), rules, from, to)
		names := map[int64]string{}
		for _, x := range s.shifts.List(tx, nil) {
			names[x.ID] = x.Name
		}
		lines := map[int64]string{}
		for _, l := range s.lines.List(tx, nil) {
			lines[l.ID] = l.Label()
		}
		window := func(id int64, i int) (kw float64, ok bool) {
			var kwh float64
			var fine time.Duration
			for _, l := range loads[id][i : i+per] {
				kwh += l.KWh
				fine += l.Fine
			}
			return kwh / rep.Window.Hours(), fine == rep.Window
		}
		var all []Peak
		for i := 0; i+per <= int(to.Sub(from)/Slot); i += per {
			at := from.Add(time.Duration(i) * Slot)
			if at.Add(rep.Window).After(now) {
				break
			}
			rep.Asked++
			sum, mains, whole := 0.0, 0, true
			for _, m := range meters {
				if m.Kind != KindMain || !m.Active {
					continue
				}
				kw, ok := window(m.ID, i)
				sum += kw
				mains++
				whole = whole && ok
			}
			rep.HasMain = rep.HasMain || mains > 0
			if mains == 0 || !whole {
				continue
			}
			rep.Windows++
			if rep.Limit > 0 && sum > rep.Limit {
				rep.Over++
			}
			all = append(all, Peak{At: at, KW: sum})
		}
		sort.SliceStable(all, func(i, j int) bool { return all[i].KW > all[j].KW })
		hours := map[int64]bool{}
		for _, p := range all {
			if len(rep.Peaks) == 10 {
				break
			}
			h := p.At.Unix() / 3600
			if hours[h] {
				continue
			}
			hours[h] = true
			_, id := cal.at(p.At)
			if p.Shift = names[id]; id == 0 {
				p.Shift = "Outside shifts"
			}
			parts := map[string]float64{}
			for _, m := range meters {
				if m.Kind == KindMain {
					continue
				}
				label := m.Label()
				if m.Kind == KindLine {
					label = lines[m.LineID]
				}
				if kw, _ := window(m.ID, int(p.At.Sub(from)/Slot)); kw > 0 {
					parts[label] += kw
				}
			}
			for label, kw := range parts {
				p.Parts = append(p.Parts, Part{label, kw})
			}
			sort.Slice(p.Parts, func(i, j int) bool { return p.Parts[i].KW > p.Parts[j].KW })
			rep.Peaks = append(rep.Peaks, p)
		}
		return nil
	})
	return rep, err
}

// Point is one shift in the energy per unit analysis.
type Point struct {
	Day      string
	Shift    string
	Qty, KWh float64
	Cost     float64
	Expected float64
	// Sum is the running total of KWh - Expected. A line that falls means
	// that energy is saved compared with the baseline.
	Sum float64
}

// PerUnit is the energy for one unit.
func (p Point) PerUnit() float64 { return ratio(p.KWh, p.Qty) }

// Diff is the energy above (+) or below (-) the baseline.
func (p Point) Diff() float64 { return round(p.KWh-p.Expected, 6) + 0 }

// Performance compares the energy of a line with its output, shift by shift.
type Performance struct {
	Line     Line
	Points   []Point
	Skipped  int // shifts with output but with gaps in the readings
	Baseline Baseline
	HasBase  bool
	KWh, Qty float64
	Cost     float64
}

// PerUnit is the energy for one unit over all points.
func (p Performance) PerUnit() float64 { return ratio(p.KWh, p.Qty) }

// CostPerUnit is the energy cost of one unit.
func (p Performance) CostPerUnit() float64 { return ratio(p.Cost, p.Qty) }

// Saved is the energy below the baseline over all points.
func (p Performance) Saved() float64 {
	if len(p.Points) == 0 {
		return 0
	}
	return 0 - p.Points[len(p.Points)-1].Sum
}

func (s *Service) performance(tx *store.Tx, lineID int64, from, to time.Time) (Performance, error) {
	var out Performance
	var err error
	if out.Line, err = s.lines.Get(tx, lineID); err != nil {
		return out, err
	}
	rules := s.rules(tx)
	start, end := midnight(from), midnight(to).AddDate(0, 0, 3)
	first, last := from.Format(dayFormat), to.Format(dayFormat)
	cal := newCalendar(s.sortedShifts(tx), rules, start, end)
	loads := s.loads(tx, start, end, time.Duration(rules.FineMin)*time.Minute, func(m Meter) bool { return m.LineID == lineID })
	price := s.prices(tx)
	active := map[int64]bool{}
	for _, m := range s.meters.List(tx, func(m Meter) bool { return m.Active }) {
		active[m.ID] = true
	}
	type key struct {
		day   string
		shift int64
	}
	qty := map[key]float64{}
	for _, o := range s.outputs.List(tx, func(o Output) bool { return o.LineID == lineID && o.Day >= first && o.Day <= last }) {
		qty[key{o.Day, o.ShiftID}] = o.Qty
	}
	for _, t := range cal.turns {
		q, ok := qty[key{t.day, t.shift.ID}]
		if !ok || t.day < first || t.day > last || t.end.After(time.Now()) {
			continue
		}
		var u Use
		for id, list := range loads {
			covered := active[id]
			for at := t.start; at.Before(t.end); at = at.Add(Slot) {
				if i := int(at.Sub(start) / Slot); i >= 0 && i < len(list) && (list[i].Known > 0) {
					x, _ := price.use(list[i], at, Slot)
					x.Time = 0
					u.add(x)
					covered = true
				}
			}
			if covered {
				u.Time += t.end.Sub(t.start)
			}
		}
		if !u.Complete() {
			out.Skipped++
			continue
		}
		out.Points = append(out.Points, Point{Day: t.day, Shift: t.shift.Name, Qty: q, KWh: u.KWh, Cost: u.Cost})
		out.KWh += u.KWh
		out.Qty += q
		out.Cost += u.Cost
	}
	for _, b := range s.baselines.List(tx, func(b Baseline) bool { return b.LineID == lineID }) {
		out.Baseline, out.HasBase = b, true // the latest one counts
	}
	if out.HasBase {
		sum := 0.0
		for i := range out.Points {
			p := &out.Points[i]
			p.Expected = out.Baseline.Expected(p.Qty)
			sum += p.Diff()
			p.Sum = round(sum, 6) + 0 // without the rests of floating point sums
		}
	}
	return out, nil
}

// Performance loads the energy per unit analysis of the factory days from and
// to, both included.
func (s *Service) Performance(lineID int64, from, to time.Time) (out Performance, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		out, err = s.performance(tx, lineID, from, to)
		return err
	})
	return out, err
}

const minPoints = 6

// fit finds the straight line kWh = base + slope x output with the smallest
// squared error.
//
//	slope = (n Σxy - Σx Σy) / (n Σx² - (Σx)²)
//	base  = (Σy - slope Σx) / n
//	r²    = 1 - Σ(y - expected)² / Σ(y - mean y)²
func fit(points []Point) (base, slope, r2 float64, ok bool) {
	n := float64(len(points))
	var sx, sy, sxx, sxy float64
	for _, p := range points {
		sx += p.Qty
		sy += p.KWh
		sxx += p.Qty * p.Qty
		sxy += p.Qty * p.KWh
	}
	d := n*sxx - sx*sx
	if n < 2 || d <= 1e-9*n*sxx {
		return 0, 0, 0, false
	}
	slope = (n*sxy - sx*sy) / d
	base = (sy - slope*sx) / n
	var rest, all float64
	for _, p := range points {
		rest += math.Pow(p.KWh-base-slope*p.Qty, 2)
		all += math.Pow(p.KWh-sy/n, 2)
	}
	if all > 0 {
		r2 = 1 - rest/all
	}
	return base, slope, r2, true
}

// SaveBaseline fits and stores the normal energy use of a line.
func (s *Service) SaveBaseline(actor string, lineID int64, from, to time.Time) error {
	return s.db.Update(func(tx *store.Tx) error {
		p, err := s.performance(tx, lineID, from, to)
		if err != nil {
			return err
		}
		if len(p.Points) < minPoints {
			return fault.Invalid("", "A baseline needs at least %d complete shifts with output. This period has %d.", minPoints, len(p.Points))
		}
		base, slope, r2, ok := fit(p.Points)
		if !ok {
			return fault.Invalid("", "The output was the same in every shift, so its effect on the energy cannot be calculated.")
		}
		if slope <= 0 {
			return fault.Invalid("", "In this period more output did not need more energy. Check the readings and the output, or choose another period.")
		}
		b := Baseline{LineID: lineID, From: from.Format(dayFormat), To: to.Format(dayFormat), Base: base, Slope: slope, R2: r2, Points: len(p.Points), By: actor}
		if err := s.baselines.Insert(tx, &b); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "set baseline", "line", lineID, b.From+" to "+b.To)
	})
}

// Alert is something that needs a person now.
type Alert struct {
	Kind string // "bad" or "warn"
	Text string
	Link string
}

// Overview is the start page.
type Overview struct {
	Day      time.Time // the current factory day
	Settings Settings
	Alerts   []Alert
	NowKW    float64 // load of the main supply between its last readings
	HasNow   bool
	Demand   float64 // last complete demand window
	DemandAt time.Time
	Shift    string // working now, empty outside shifts
	Standby  []StandbyRow
	Meters   []MeterView
	Lines    int
	Shifts   int
	Tariffs  int
}

// StandbyRow is the energy of a line outside all shifts.
type StandbyRow struct {
	Line Line
	Use  Use
}

// Yearly projects the cost of the time outside shifts to a year.
func (r StandbyRow) Yearly(days int) float64 { return r.Use.Cost / float64(days) * 365 }

// StandbyDays is the number of whole days in the standby table.
const StandbyDays = 7

// Overview collects what needs attention now.
func (s *Service) Overview() (Overview, error) {
	var o Overview
	now := time.Now()
	err := s.db.View(func(tx *store.Tx) error {
		rules := s.rules(tx)
		fine := time.Duration(rules.FineMin) * time.Minute
		o.Settings = rules
		o.Meters = s.meterViews(tx, true)
		o.Lines, o.Shifts, o.Tariffs = s.lines.Count(tx, nil), s.shifts.Count(tx, nil), s.tariffs.Count(tx, nil)
		cal := newCalendar(s.shifts.List(tx, nil), rules, now.AddDate(0, 0, -8), now)
		dayText, shiftID := cal.at(now)
		o.Day, _ = time.ParseInLocation(dayFormat, dayText, time.Local)
		if shiftID != 0 {
			x, err := s.shifts.Get(tx, shiftID)
			if err != nil {
				return err
			}
			o.Shift = x.Name
		}
		load := map[int64]float64{}
		mains, measured := 0, 0
		for _, m := range o.Meters {
			if m.Silent {
				text := m.Label() + " has sent no reading yet."
				if m.Has {
					text = m.Label() + ": last reading " + m.Last.At().Local().Format("2 Jan 15:04") + "."
				}
				o.Alerts = append(o.Alerts, Alert{"warn", text, "meter"})
			}
			if m.Kind == KindMain {
				mains++
				if m.HasKW {
					measured++
					o.NowKW += m.KW
				}
			}
			if m.HasKW && m.LineID != 0 {
				load[m.LineID] += m.KW
			}
		}
		o.HasNow = mains > 0 && measured == mains
		lines := s.sortedLines(tx, true)
		if shiftID == 0 {
			for _, l := range lines {
				if l.StandbyKW > 0 && load[l.ID] > l.StandbyKW {
					o.Alerts = append(o.Alerts, Alert{"bad", l.Label() + " draws " + number(load[l.ID]) + " kW while no shift works. Accepted: " + number(l.StandbyKW) + " kW.", "line"})
				}
			}
		}

		// The last complete demand window of the main supply.
		window := time.Duration(rules.DemandMin) * time.Minute
		day := midnight(now)
		at := day.Add(now.Sub(day) / window * window).Add(-window)
		if o.HasNow {
			sum, whole := 0.0, true
			for _, list := range s.loads(tx, at, at.Add(window), fine, func(m Meter) bool { return m.Kind == KindMain && m.Active }) {
				var f time.Duration
				for _, l := range list {
					sum += l.KWh
					f += l.Fine
				}
				whole = whole && f == window
			}
			if whole {
				o.Demand, o.DemandAt = sum/window.Hours(), at
				if rules.LimitKW > 0 && o.Demand >= rules.LimitKW*rules.WarnPct/100 {
					kind := "warn"
					if o.Demand > rules.LimitKW {
						kind = "bad"
					}
					o.Alerts = append(o.Alerts, Alert{kind, "The factory demand was " + number(o.Demand) + " kW from " + at.Local().Format("15:04") + ". Agreed limit: " + number(rules.LimitKW) + " kW.", "peak"})
				}
			}
		}

		from := day.AddDate(0, 0, -StandbyDays)
		price := s.prices(tx)
		loads := s.loads(tx, from, day, fine, func(m Meter) bool { return m.LineID != 0 })
		for _, l := range lines {
			row := StandbyRow{Line: l}
			for _, m := range s.meters.List(tx, func(m Meter) bool { return m.LineID == l.ID }) {
				for i, x := range loads[m.ID] {
					at := from.Add(time.Duration(i) * Slot)
					if _, id := cal.at(at); id == 0 && x.Known > 0 {
						u, _ := price.use(x, at, Slot)
						row.Use.add(u)
					}
				}
			}
			if row.Use.KWh > 0 {
				o.Standby = append(o.Standby, row)
			}
		}
		sort.SliceStable(o.Standby, func(i, j int) bool { return o.Standby[i].Use.KWh > o.Standby[j].Use.KWh })
		return nil
	})
	return o, err
}
