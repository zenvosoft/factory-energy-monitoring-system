package domain

import (
	"encoding/csv"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/fault"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/store"
)

const maxDrift = 2 * time.Minute

func checkTime(at time.Time) error {
	if at.After(time.Now().Add(maxDrift)) {
		return fault.Invalid("at", "The time %s is in the future.", at.Local().Format("2 Jan 2006 15:04"))
	}
	if at.Year() < 2000 {
		return fault.Invalid("at", "Enter the date and time of the reading.")
	}
	return nil
}

func checkValue(v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1e12 {
		return fault.Invalid("value", "A reading is a number from 0 to 1,000,000,000,000.")
	}
	return nil
}

// Entry is a register reading of one meter.
type Entry struct {
	MeterID int64
	Value   float64
}

// AddReadings records a round of register readings taken at one time. Either
// all are stored or none.
func (s *Service) AddReadings(actor string, at time.Time, list []Entry, note string) error {
	if err := checkTime(at); err != nil {
		return err
	}
	if len(list) == 0 {
		return fault.Invalid("", "Enter at least one reading.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		var codes []string
		for _, e := range list {
			m, err := s.usable(tx, e.MeterID, TypeRegister)
			if err != nil {
				return err
			}
			if err := checkValue(e.Value); err != nil {
				return err
			}
			b := s.openBook(tx, m)
			added, err := b.add(Mark{T: at.Unix(), V: e.Value, By: actor, Note: note})
			if err != nil {
				return err
			}
			if !added {
				return fault.Invalid("value", "%s already has this reading.", m.Code)
			}
			if err := s.save(tx, b); err != nil {
				return err
			}
			codes = append(codes, fmt.Sprintf("%s %v", m.Code, e.Value))
		}
		return s.log.Add(tx, actor, "recorded readings", "meter", list[0].MeterID, at.Local().Format("2006-01-02 15:04")+": "+strings.Join(codes, ", "))
	})
}

func (s *Service) usable(tx *store.Tx, id int64, kind string) (Meter, error) {
	m, err := s.meters.Get(tx, id)
	switch {
	case err != nil:
		return m, err
	case !m.Active:
		return m, fault.Invalid("meter", "Meter %s is not in use.", m.Code)
	case m.Type != kind && kind == TypeRegister:
		return m, fault.Invalid("meter", "Meter %s reports the energy of intervals, not a register value.", m.Code)
	case m.Type != kind:
		return m, fault.Invalid("meter", "Meter %s reports a register value, not the energy of intervals.", m.Code)
	}
	return m, nil
}

func (s *Service) byCode(tx *store.Tx, code string) (Meter, bool) {
	return s.meters.First(tx, func(m Meter) bool { return same(m.Code, code) })
}

// Receive records a register value from the API. Values from machines are not
// written to the audit trail, because the readings are the record.
func (s *Service) Receive(code string, value float64, at time.Time) (added bool, err error) {
	if at.IsZero() {
		at = time.Now()
	}
	if err := checkTime(at); err != nil {
		return false, err
	}
	if err := checkValue(value); err != nil {
		return false, err
	}
	err = s.db.Update(func(tx *store.Tx) error {
		m, ok := s.byCode(tx, code)
		if !ok {
			return store.ErrNotFound
		}
		if m, err = s.usable(tx, m.ID, TypeRegister); err != nil {
			return err
		}
		b := s.openBook(tx, m)
		if added, err = b.add(Mark{T: at.Unix(), V: value}); err != nil {
			return err
		}
		return s.save(tx, b)
	})
	return added, err
}

// ReceiveInterval records the energy used in the minutes before at.
func (s *Service) ReceiveInterval(code string, kwh, minutes float64, at time.Time) (added bool, err error) {
	if at.IsZero() {
		at = time.Now()
	}
	if err := checkTime(at); err != nil {
		return false, err
	}
	if err := checkValue(kwh); err != nil {
		return false, err
	}
	if minutes < 1 || minutes > 1440 {
		return false, fault.Invalid("minutes", "An interval lasts from 1 to 1440 minutes.")
	}
	err = s.db.Update(func(tx *store.Tx) error {
		m, ok := s.byCode(tx, code)
		if !ok {
			return store.ErrNotFound
		}
		if m, err = s.usable(tx, m.ID, TypeInterval); err != nil {
			return err
		}
		b := s.openBook(tx, m)
		if added, err = b.addInterval(at.Unix()-int64(minutes*60), at.Unix(), kwh, "", ""); err != nil {
			return err
		}
		return s.save(tx, b)
	})
	return added, err
}

// Replace records that a meter was changed for another one.
func (s *Service) Replace(actor string, id int64, at time.Time, last *float64, first, factor, rollover float64, note string) error {
	if err := checkTime(at); err != nil {
		return err
	}
	if factor <= 0 {
		return fault.Invalid("factor", "The factor must be more than zero.")
	}
	if rollover > 0 && first >= rollover {
		return fault.Invalid("first", "The first value must be lower than the count at which the register starts again.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		m, err := s.usable(tx, id, TypeRegister)
		if err != nil {
			return err
		}
		b := s.openBook(tx, m)
		if err := b.replace(at.Unix(), last, first, factor, actor, note); err != nil {
			return err
		}
		if err := s.save(tx, b); err != nil {
			return err
		}
		m.Factor, m.Rollover = factor, rollover
		if err := s.meters.Update(tx, &m); err != nil {
			return err
		}
		end := "last value not known"
		if last != nil {
			end = fmt.Sprintf("last value %v", *last)
		}
		return s.log.Add(tx, actor, "meter changed", "meter", id, fmt.Sprintf("%s, new meter starts at %v with factor %v. %s", end, first, factor, note))
	})
}

// DeleteReading removes a wrong reading.
func (s *Service) DeleteReading(actor string, id, t int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		m, err := s.meters.Get(tx, id)
		if err != nil {
			return err
		}
		b := s.openBook(tx, m)
		mark, err := b.delete(t)
		if err != nil {
			return err
		}
		if err := s.save(tx, b); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "deleted reading", "meter", id, fmt.Sprintf("%v of %s: %s", mark.V, local(t), reason))
	})
}

// ReadingRow is a reading with the energy since the one before.
type ReadingRow struct {
	Mark
	Meter Meter
	KWh   float64
	Hours float64 // since the reading before, zero for a first reading
}

// KW is the mean load since the reading before.
func (r ReadingRow) KW() float64 {
	if r.Hours <= 0 {
		return 0
	}
	return r.KWh / r.Hours
}

// ReadingFilter selects readings in [From, To).
type ReadingFilter struct {
	From, To time.Time
	MeterID  int64
	HandOnly bool
}

// Readings lists readings, newest first.
func (s *Service) Readings(f ReadingFilter) (out []ReadingRow, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		want := func(m Meter) bool { return f.MeterID == 0 || m.ID == f.MeterID }
		all := s.marks(tx, f.From, f.To, want)
		for _, m := range s.meters.List(tx, want) {
			marks := all[m.ID]
			for i, x := range marks {
				at := x.At()
				if at.Before(f.From) || !at.Before(f.To) || (f.HandOnly && x.By == "") {
					continue
				}
				row := ReadingRow{Mark: x, Meter: m}
				if i > 0 && !x.Start {
					row.KWh = (x.V - marks[i-1].V + x.R) * x.F
					row.Hours = float64(x.T-marks[i-1].T) / 3600
				}
				out = append(out, row)
			}
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].T > out[j].T })
	return out, err
}

// MeterView is a meter with its latest reading.
type MeterView struct {
	Meter
	Line    string
	Has     bool // at least one reading
	Last    Mark
	KW      float64 // load between the last two readings
	HasKW   bool
	Silent  bool
	Started bool // the last reading is the first of a register
}

// MeterViews lists meters with their latest readings.
func (s *Service) MeterViews(activeOnly bool) (out []MeterView, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		out = s.meterViews(tx, activeOnly)
		return nil
	})
	return out, err
}

func (s *Service) meterViews(tx *store.Tx, activeOnly bool) []MeterView {
	fine := time.Duration(s.rules(tx).FineMin) * time.Minute
	var out []MeterView
	// The latest day with readings and one day more are enough for the load.
	now := time.Now()
	recent := s.marks(tx, now.AddDate(0, 0, -1), now.AddDate(0, 0, 1), nil)
	for _, m := range s.sortedMeters(tx, func(m Meter) bool { return !activeOnly || m.Active }) {
		v := MeterView{Meter: m}
		if m.LineID != 0 {
			if l, err := s.lines.Get(tx, m.LineID); err == nil {
				v.Line = l.Code
			}
		}
		marks := recent[m.ID]
		if n := len(marks); n > 0 {
			v.Has, v.Last, v.Started = true, marks[n-1], marks[n-1].Start
			age := time.Since(v.Last.At())
			v.Silent = m.SilenceMin > 0 && age > time.Duration(m.SilenceMin)*time.Minute
			// Go back at least ten minutes: a register that shows whole kWh gives
			// no useful load over a few seconds.
			kwh, j := 0.0, n-1
			for ; j > 0 && !marks[j].Start && v.Last.T-marks[j].T < 600; j-- {
				kwh += (marks[j].V - marks[j-1].V + marks[j].R) * marks[j].F
			}
			if step := time.Duration(v.Last.T-marks[j].T) * time.Second; step > 0 && step <= fine && age <= 2*fine {
				v.HasKW, v.KW = true, kwh/step.Hours()
			}
		} else {
			v.Silent = m.SilenceMin > 0
		}
		out = append(out, v)
	}
	return out
}

// ImportResult says what an import did.
type ImportResult struct {
	Rows, Added, Repeated int
	Meters                []string
}

const maxImport = 100000

// Import reads a CSV file with the columns meter, time and either reading
// (register value) or kwh (energy of an interval that ends at time). Lines
// without column names are meter, time, reading. minutes is the length of the
// intervals. Nothing is stored when one line is wrong.
func (s *Service) Import(actor, text string, minutes int64) (res ImportResult, err error) {
	text = strings.TrimPrefix(strings.TrimSpace(text), "\ufeff")
	if text == "" {
		return res, fault.Invalid("file", "Choose a file or paste the lines.")
	}
	head, _, _ := strings.Cut(text, "\n")
	comma := ','
	for _, c := range []rune{';', '\t'} {
		if strings.ContainsRune(head, c) {
			comma = c
		}
	}
	r := csv.NewReader(strings.NewReader(text))
	r.Comma, r.TrimLeadingSpace, r.FieldsPerRecord = comma, true, -1
	rows, perr := r.ReadAll()
	if perr != nil {
		return res, fault.Invalid("file", "The file is not valid CSV: %v", perr)
	}
	if len(rows) > maxImport {
		return res, fault.Invalid("file", "Import at most %d lines at once.", maxImport)
	}
	col := map[string]int{"meter": -1, "time": -1, "reading": -1, "kwh": -1}
	named := false
	for i, h := range rows[0] {
		h = strings.ToLower(strings.TrimSpace(h))
		if _, known := col[h]; known {
			col[h] = i
			named = true
		}
	}
	first := 1
	if _, isTime := parseTime(append(rows[0], "", "")[1]); !named && isTime {
		// Lines without names: meter, time, reading.
		first, col["meter"], col["time"], col["reading"] = 0, 0, 1, 2
	}
	valueCol, kind := col["reading"], TypeRegister
	if valueCol < 0 {
		valueCol, kind = col["kwh"], TypeInterval
	}
	if col["meter"] < 0 || col["time"] < 0 || valueCol < 0 {
		return res, fault.Invalid("file", "The first line must name the columns meter, time and either reading or kwh.")
	}
	if kind == TypeInterval && minutes < 1 {
		return res, fault.Invalid("minutes", "Enter the length of the intervals in minutes.")
	}
	type line struct {
		no    int
		at    time.Time
		value float64
	}
	byMeter := map[string][]line{}
	for i, row := range rows[first:] {
		no := i + first + 1
		if len(row) <= max(col["meter"], col["time"], valueCol) {
			return res, fault.Invalid("file", "Line %d has too few columns.", no)
		}
		at, ok := parseTime(row[col["time"]])
		if !ok {
			return res, fault.Invalid("file", "Line %d: the time %q is not understood. Use 2026-12-31 06:00.", no, row[col["time"]])
		}
		if err := checkTime(at); err != nil {
			return res, fault.Invalid("file", "Line %d: %v", no, err)
		}
		number := strings.TrimSpace(row[valueCol])
		if comma != ',' {
			number = strings.Replace(number, ",", ".", 1)
		}
		v, err := strconv.ParseFloat(number, 64)
		if err != nil || checkValue(v) != nil {
			return res, fault.Invalid("file", "Line %d: %q is not a valid number.", no, row[valueCol])
		}
		code := strings.ToUpper(strings.TrimSpace(row[col["meter"]]))
		byMeter[code] = append(byMeter[code], line{no, at, v})
		res.Rows++
	}
	if res.Rows == 0 {
		return res, fault.Invalid("file", "The file has no lines below the column names.")
	}
	err = s.db.Update(func(tx *store.Tx) error {
		for code, lines := range byMeter {
			m, ok := s.byCode(tx, code)
			if !ok {
				return fault.Invalid("file", "Line %d: there is no meter %s.", lines[0].no, code)
			}
			if _, err := s.usable(tx, m.ID, kind); err != nil {
				return fault.Invalid("file", "Line %d: %v", lines[0].no, err)
			}
			sort.SliceStable(lines, func(i, j int) bool { return lines[i].at.Before(lines[j].at) })
			b := s.openBook(tx, m)
			for _, l := range lines {
				var added bool
				var err error
				if kind == TypeRegister {
					added, err = b.add(Mark{T: l.at.Unix(), V: l.value, By: actor, Note: "import"})
				} else {
					added, err = b.addInterval(l.at.Unix()-minutes*60, l.at.Unix(), l.value, actor, "import")
				}
				if err != nil {
					return fault.Invalid("file", "Line %d: %v", l.no, err)
				}
				if added {
					res.Added++
				} else {
					res.Repeated++
				}
			}
			if err := s.save(tx, b); err != nil {
				return err
			}
			res.Meters = append(res.Meters, m.Code)
		}
		sort.Strings(res.Meters)
		return s.log.Add(tx, actor, "imported readings", "meter", 0,
			fmt.Sprintf("%d new of %d lines for %s", res.Added, res.Rows, strings.Join(res.Meters, ", ")))
	})
	return res, err
}

func parseTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02T15:04:05", "2006-01-02T15:04", "02.01.2006 15:04", "02.01.2006 15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// OutputRow is an output with its names.
type OutputRow struct {
	Output
	Line  Line
	Shift Shift
}

// SaveOutput records what a line made in a shift. A second entry for the same
// shift replaces the first one.
func (s *Service) SaveOutput(actor string, o Output) (replaced bool, err error) {
	if o.Qty < 0 || o.Qty > 1e12 || math.IsNaN(o.Qty) {
		return false, fault.Invalid("qty", "The output must be zero or more.")
	}
	day, err := time.ParseInLocation(dayFormat, o.Day, time.Local)
	if err != nil {
		return false, fault.Invalid("day", "Enter the day as 2026-12-31.")
	}
	err = s.db.Update(func(tx *store.Tx) error {
		l, err := s.lines.Get(tx, o.LineID)
		if err != nil {
			return err
		}
		if !l.Active {
			return fault.Invalid("line_id", "Line %s is not in use.", l.Code)
		}
		sh, err := s.shifts.Get(tx, o.ShiftID)
		if err != nil {
			return err
		}
		start := time.Time{}
		for _, x := range newCalendar([]Shift{sh}, s.rules(tx), day, day.AddDate(0, 0, 1)).turns {
			if x.day == o.Day {
				start = x.start
			}
		}
		if start.IsZero() {
			return fault.Invalid("shift_id", "%s does not work on %s.", sh.Name, day.Format("Monday 2 January 2006"))
		}
		if start.After(time.Now()) {
			return fault.Invalid("day", "This shift has not started yet.")
		}
		o.By = actor
		old, exists := s.outputs.First(tx, func(x Output) bool { return x.LineID == o.LineID && x.ShiftID == o.ShiftID && x.Day == o.Day })
		detail := fmt.Sprintf("%s, %s %s: %v %s", l.Code, o.Day, sh.Name, o.Qty, l.Unit)
		if !exists {
			if err := s.outputs.Insert(tx, &o); err != nil {
				return err
			}
			return s.log.Add(tx, actor, "recorded output", "line", l.ID, detail)
		}
		replaced = true
		o.Meta = old.Meta
		if err := s.outputs.Update(tx, &o); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "corrected output", "line", l.ID, fmt.Sprintf("%s, was %v", detail, old.Qty))
	})
	return replaced, err
}

// DeleteOutput removes an output entered by mistake.
func (s *Service) DeleteOutput(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		o, err := s.outputs.Get(tx, id)
		if err != nil {
			return err
		}
		if err := s.outputs.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "deleted output", "line", o.LineID, fmt.Sprintf("%s: %v", o.Day, o.Qty))
	})
}

// Outputs lists output between two days, newest first.
func (s *Service) Outputs(from, to string, lineID int64) (out []OutputRow, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		for _, o := range s.outputs.List(tx, func(o Output) bool {
			return o.Day >= from && o.Day <= to && (lineID == 0 || o.LineID == lineID)
		}) {
			row := OutputRow{Output: o}
			if row.Line, err = s.lines.Get(tx, o.LineID); err != nil {
				return err
			}
			if row.Shift, err = s.shifts.Get(tx, o.ShiftID); err != nil {
				return err
			}
			out = append(out, row)
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Day != out[j].Day {
			return out[i].Day > out[j].Day
		}
		return out[i].ID > out[j].ID
	})
	return out, err
}

// LineByCode finds a line for the API.
func (s *Service) LineByCode(code string) (l Line, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		v, ok := s.lines.First(tx, func(x Line) bool { return same(x.Code, code) })
		if !ok {
			return store.ErrNotFound
		}
		l = v
		return nil
	})
	return l, err
}

// ShiftFor finds the shift with a name that works on a day.
func (s *Service) ShiftFor(name, day string) (v Shift, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		x, ok := s.shifts.First(tx, func(x Shift) bool { return same(x.Name, name) && x.inForce(day) })
		if !ok {
			return fault.Invalid("shift", "There is no shift %q on %s.", name, day)
		}
		v = x
		return nil
	})
	return v, err
}
