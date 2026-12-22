package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/audit"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/fault"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/store"
)

// Service is the entry point to all operations.
type Service struct {
	db        *store.DB
	log       *audit.Log
	settings  *store.Table[Settings, *Settings]
	lines     *store.Table[Line, *Line]
	meters    *store.Table[Meter, *Meter]
	days      *store.Table[MeterDay, *MeterDay]
	shifts    *store.Table[Shift, *Shift]
	tariffs   *store.Table[Tariff, *Tariff]
	bands     *store.Table[Band, *Band]
	outputs   *store.Table[Output, *Output]
	baselines *store.Table[Baseline, *Baseline]
	measures  *store.Table[Measure, *Measure]
}

// New registers the tables.
func New(db *store.DB, log *audit.Log) *Service {
	return &Service{
		db:        db,
		log:       log,
		settings:  store.NewTable[Settings](db, "settings"),
		lines:     store.NewTable[Line](db, "lines"),
		meters:    store.NewTable[Meter](db, "meters"),
		days:      store.NewTable[MeterDay](db, "meter_days"),
		shifts:    store.NewTable[Shift](db, "shifts"),
		tariffs:   store.NewTable[Tariff](db, "tariffs"),
		bands:     store.NewTable[Band](db, "bands"),
		outputs:   store.NewTable[Output](db, "outputs"),
		baselines: store.NewTable[Baseline](db, "baselines"),
		measures:  store.NewTable[Measure](db, "measures"),
	}
}

func (s *Service) rules(tx *store.Tx) Settings {
	if v, ok := s.settings.First(tx, nil); ok {
		return v
	}
	return defaults()
}

// Settings returns the site rules.
func (s *Service) Settings() (v Settings, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		v = s.rules(tx)
		return nil
	})
	return v, err
}

// SaveSettings replaces the site rules.
func (s *Service) SaveSettings(actor string, v Settings) error {
	if v.DayStart%15 != 0 {
		return fault.Invalid("day_start", "The factory day must start on a quarter of an hour.")
	}
	if v.DemandMin != 15 && v.DemandMin != 30 && v.DemandMin != 60 {
		return fault.Invalid("demand_min", "The demand is averaged over 15, 30 or 60 minutes.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		old, exists := s.settings.First(tx, nil)
		var err error
		if exists {
			v.Meta = old.Meta
			err = s.settings.Update(tx, &v)
		} else {
			err = s.settings.Insert(tx, &v)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "settings", v.ID,
			fmt.Sprintf("day starts %s, demand limit %v kW over %d min", clockText(v.DayStart), v.LimitKW, v.DemandMin))
	})
}

// changed refuses to overwrite a record that somebody else saved meanwhile.
func changed(old store.Meta, version int64) error {
	if old.Version != version {
		return fault.Invalid("version", "Someone else changed this record. Reload the page and try again.")
	}
	return nil
}

// SaveLine adds a line when l.ID is zero and changes it otherwise.
func (s *Service) SaveLine(actor string, l Line) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.lines.First(tx, func(x Line) bool { return x.ID != l.ID && same(x.Code, l.Code) }); dup {
			return fault.Invalid("code", "Line %s already exists.", l.Code)
		}
		if l.ID == 0 {
			l.Active = true
			if err := s.lines.Insert(tx, &l); err != nil {
				return err
			}
			return s.log.Add(tx, actor, "created", "line", l.ID, l.Label())
		}
		old, err := s.lines.Get(tx, l.ID)
		if err != nil {
			return err
		}
		if err := changed(old.Meta, l.Version); err != nil {
			return err
		}
		if old.Active && !l.Active {
			if m, used := s.meters.First(tx, func(m Meter) bool { return m.Active && m.LineID == l.ID }); used {
				return fault.Invalid("active", "Meter %s still measures this line. Take it out of use first.", m.Code)
			}
		}
		if old.Unit != l.Unit && s.outputs.Count(tx, func(o Output) bool { return o.LineID == l.ID }) > 0 {
			return fault.Invalid("unit", "Output was already recorded in %s, so the unit cannot change.", old.Unit)
		}
		if err := s.lines.Update(tx, &l); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "line", l.ID, fmt.Sprintf("%s, standby %v kW, in use %v", l.Label(), l.StandbyKW, l.Active))
	})
	return l.ID, err
}

// Lines lists lines by code.
func (s *Service) Lines(activeOnly bool) (out []Line, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		out = s.sortedLines(tx, activeOnly)
		return nil
	})
	return out, err
}

func (s *Service) sortedLines(tx *store.Tx, activeOnly bool) []Line {
	out := s.lines.List(tx, func(l Line) bool { return !activeOnly || l.Active })
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Code) < strings.ToLower(out[j].Code) })
	return out
}

// Line returns one line.
func (s *Service) Line(id int64) (l Line, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		l, err = s.lines.Get(tx, id)
		return err
	})
	return l, err
}

// SaveMeter adds a meter when m.ID is zero and changes it otherwise.
func (s *Service) SaveMeter(actor string, m Meter) (int64, error) {
	if m.Kind == KindLine && m.LineID == 0 {
		return 0, fault.Invalid("line_id", "Choose the line that this meter measures.")
	}
	if m.Kind != KindLine {
		m.LineID = 0
	}
	if m.Type == TypeInterval {
		m.Factor, m.Rollover = 1, 0
	}
	if m.Factor <= 0 {
		return 0, fault.Invalid("factor", "The factor must be more than zero. Use 1 for a meter that shows kWh.")
	}
	if m.MaxKW <= 0 {
		return 0, fault.Invalid("max_kw", "Enter the highest load that this supply can carry. It is used to refuse typing errors.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.meters.First(tx, func(x Meter) bool { return x.ID != m.ID && same(x.Code, m.Code) }); dup {
			return fault.Invalid("code", "Meter %s already exists.", m.Code)
		}
		if m.LineID != 0 {
			l, err := s.lines.Get(tx, m.LineID)
			if err != nil {
				return fault.Invalid("line_id", "This line does not exist.")
			}
			if !l.Active && m.Active {
				return fault.Invalid("line_id", "Line %s is not in use.", l.Code)
			}
		}
		if m.ID == 0 {
			if err := s.meters.Insert(tx, &m); err != nil {
				return err
			}
			return s.log.Add(tx, actor, "created", "meter", m.ID, m.Label()+", "+m.KindText())
		}
		old, err := s.meters.Get(tx, m.ID)
		if err != nil {
			return err
		}
		if err := changed(old.Meta, m.Version); err != nil {
			return err
		}
		hasReadings := s.days.Count(tx, func(d MeterDay) bool { return d.MeterID == m.ID }) > 0
		if hasReadings && old.Type != m.Type {
			return fault.Invalid("type", "The meter already has readings, so it cannot change between register and intervals. Add a new meter.")
		}
		detail := fmt.Sprintf("%s, %s, factor %v, at most %v kW, in use %v", m.Label(), m.KindText(), m.Factor, m.MaxKW, m.Active)
		if hasReadings && old.Factor != m.Factor {
			b := s.openBook(tx, old)
			b.refactor(m.Factor)
			if err := s.save(tx, b); err != nil {
				return err
			}
			detail += fmt.Sprintf(". Factor corrected from %v for all readings since the last meter change", old.Factor)
		}
		if err := s.meters.Update(tx, &m); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "meter", m.ID, detail)
	})
	return m.ID, err
}

func (s *Service) sortedMeters(tx *store.Tx, keep func(Meter) bool) []Meter {
	out := s.meters.List(tx, keep)
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Code) < strings.ToLower(out[j].Code) })
	return out
}

// Meters lists meters by code.
func (s *Service) Meters(activeOnly bool) (out []Meter, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		out = s.sortedMeters(tx, func(m Meter) bool { return !activeOnly || m.Active })
		return nil
	})
	return out, err
}

// Meter returns one meter.
func (s *Service) Meter(id int64) (m Meter, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		m, err = s.meters.Get(tx, id)
		return err
	})
	return m, err
}

// SaveShift adds or changes a shift. Shifts may not overlap, because every
// moment belongs to one shift or to none.
func (s *Service) SaveShift(actor string, v Shift) (int64, error) {
	if v.Start%15 != 0 {
		return 0, fault.Invalid("start", "Shifts must start on a quarter of an hour.")
	}
	if v.Length%15 != 0 {
		return 0, fault.Invalid("end", "Shifts must end on a quarter of an hour.")
	}
	if v.Length <= 0 || v.Length > 1440 {
		return 0, fault.Invalid("end", "A shift lasts between 15 minutes and 24 hours.")
	}
	if v.Days == 0 {
		return 0, fault.Invalid("day_1", "Choose at least one weekday.")
	}
	if v.From != "" && v.Until != "" && v.Until < v.From {
		return 0, fault.Invalid("until", "The last day is before the first day.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if x, clash := s.shifts.First(tx, func(x Shift) bool { return x.ID != v.ID && datesMeet(x, v) && overlap(x, v) }); clash {
			return fault.Invalid("start", "This overlaps the shift %s, %s on %s.", x.Name, x.Hours(), x.DayText())
		}
		if v.ID == 0 {
			if err := s.shifts.Insert(tx, &v); err != nil {
				return err
			}
			return s.log.Add(tx, actor, "created", "shift", v.ID, v.Name+" "+v.Hours()+" "+v.DayText())
		}
		old, err := s.shifts.Get(tx, v.ID)
		if err != nil {
			return err
		}
		if err := changed(old.Meta, v.Version); err != nil {
			return err
		}
		if err := s.shifts.Update(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "shift", v.ID, v.Name+" "+v.Hours()+" "+v.DayText())
	})
	return v.ID, err
}

func datesMeet(a, b Shift) bool {
	return (a.Until == "" || b.From == "" || b.From <= a.Until) && (b.Until == "" || a.From == "" || a.From <= b.Until)
}

// overlap compares two shifts on a week of 672 quarters.
func overlap(a, b Shift) bool {
	var week [672]bool
	mark := func(x Shift, hit func(i int) bool) bool {
		for d := 0; d < 7; d++ {
			if !x.Works(time.Weekday(d)) {
				continue
			}
			for q := 0; q < x.Length/15; q++ {
				if hit((d*96 + x.Start/15 + q) % 672) {
					return true
				}
			}
		}
		return false
	}
	mark(a, func(i int) bool { week[i] = true; return false })
	return mark(b, func(i int) bool { return week[i] })
}

// Shifts lists shifts by start.
func (s *Service) Shifts() (out []Shift, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		out = s.sortedShifts(tx)
		return nil
	})
	return out, err
}

func (s *Service) sortedShifts(tx *store.Tx) []Shift {
	start := s.rules(tx).DayStart
	out := s.shifts.List(tx, nil)
	sort.SliceStable(out, func(i, j int) bool { return (out[i].Start-start+1440)%1440 < (out[j].Start-start+1440)%1440 })
	return out
}

// Shift returns one shift.
func (s *Service) Shift(id int64) (v Shift, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		v, err = s.shifts.Get(tx, id)
		return err
	})
	return v, err
}

// SaveTariff adds or changes a price list.
func (s *Service) SaveTariff(actor string, v Tariff) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error {
		if x, dup := s.tariffs.First(tx, func(x Tariff) bool { return x.ID != v.ID && x.From == v.From }); dup {
			return fault.Invalid("from", "The tariff %s already starts on this day.", x.Name)
		}
		detail := fmt.Sprintf("%s from %s, %v per kWh, %v kg CO2 per kWh", v.Name, v.From, v.Price, v.CO2)
		if v.ID == 0 {
			if err := s.tariffs.Insert(tx, &v); err != nil {
				return err
			}
			return s.log.Add(tx, actor, "created", "tariff", v.ID, detail)
		}
		old, err := s.tariffs.Get(tx, v.ID)
		if err != nil {
			return err
		}
		if err := changed(old.Meta, v.Version); err != nil {
			return err
		}
		if err := s.tariffs.Update(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "tariff", v.ID, detail)
	})
	return v.ID, err
}

// DeleteTariff removes a price list that has not been used yet.
func (s *Service) DeleteTariff(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		v, err := s.tariffs.Get(tx, id)
		if err != nil {
			return err
		}
		if v.From <= time.Now().Format(dayFormat) {
			return fault.Invalid("", "This tariff is or was in force, so reports depend on it. Correct it instead.")
		}
		for _, b := range s.bands.List(tx, func(b Band) bool { return b.TariffID == id }) {
			if err := s.bands.Delete(tx, b.ID); err != nil {
				return err
			}
		}
		if err := s.tariffs.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "deleted", "tariff", id, v.Name+" from "+v.From)
	})
}

// TariffView is a tariff with its bands.
type TariffView struct {
	Tariff
	Bands   []Band
	Current bool
	Past    bool
}

// Tariffs lists price lists, newest first.
func (s *Service) Tariffs() (out []TariffView, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		today := time.Now().Format(dayFormat)
		list := s.tariffs.List(tx, nil)
		sort.Slice(list, func(i, j int) bool { return list[i].From > list[j].From })
		found := false
		for _, t := range list {
			v := TariffView{Tariff: t, Bands: s.sortedBands(tx, t.ID), Past: found}
			if !found && t.From <= today {
				v.Current, found = true, true
			}
			out = append(out, v)
		}
		return nil
	})
	return out, err
}

// Tariff returns one price list.
func (s *Service) Tariff(id int64) (v TariffView, err error) {
	list, err := s.Tariffs()
	for _, t := range list {
		if t.ID == id {
			return t, nil
		}
	}
	if err == nil {
		err = store.ErrNotFound
	}
	return v, err
}

func (s *Service) sortedBands(tx *store.Tx, tariffID int64) []Band {
	out := s.bands.List(tx, func(b Band) bool { return b.TariffID == tariffID })
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

// AddBand adds a time with its own price to a tariff.
func (s *Service) AddBand(actor string, b Band) error {
	switch {
	case b.Start%15 != 0 || b.Length%15 != 0:
		return fault.Invalid("start", "Price times must start and end on a quarter of an hour.")
	case b.Length <= 0 || b.Length > 1440:
		return fault.Invalid("end", "A price time lasts between 15 minutes and 24 hours.")
	case b.Days == 0:
		return fault.Invalid("day_1", "Choose at least one weekday.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		if _, err := s.tariffs.Get(tx, b.TariffID); err != nil {
			return err
		}
		for _, x := range s.sortedBands(tx, b.TariffID) {
			if overlap(Shift{Start: x.Start, Length: x.Length, Days: x.Days}, Shift{Start: b.Start, Length: b.Length, Days: b.Days}) {
				return fault.Invalid("start", "This overlaps %s, %s on %s.", x.Name, x.Hours(), x.DayText())
			}
		}
		if err := s.bands.Insert(tx, &b); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "added price time", "tariff", b.TariffID, fmt.Sprintf("%s %s %s: %v", b.Name, b.Hours(), b.DayText(), b.Price))
	})
}

// DeleteBand removes a price time.
func (s *Service) DeleteBand(actor string, id int64) (tariffID int64, err error) {
	err = s.db.Update(func(tx *store.Tx) error {
		b, err := s.bands.Get(tx, id)
		if err != nil {
			return err
		}
		tariffID = b.TariffID
		if err := s.bands.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "removed price time", "tariff", b.TariffID, b.Name+" "+b.Hours())
	})
	return tariffID, err
}

// History returns the audit entries of one record, newest first.
func (s *Service) History(entity string, id int64) (out []audit.Entry, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		out = s.log.For(tx, entity, id)
		return nil
	})
	if len(out) > 20 {
		out = out[:20]
	}
	return out, err
}
