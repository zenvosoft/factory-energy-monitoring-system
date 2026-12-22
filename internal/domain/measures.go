package domain

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/fault"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/store"
)

func number(v float64) string { return strconv.FormatFloat(round(v, 1), 'f', -1, 64) }

// SaveMeasure adds or changes a saving measure. Its state changes only
// through MoveMeasure.
func (s *Service) SaveMeasure(actor string, m Measure) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error {
		if m.LineID != 0 {
			if _, err := s.lines.Get(tx, m.LineID); err != nil {
				return fault.Invalid("line_id", "This line does not exist.")
			}
		}
		if m.ID == 0 {
			m.State = Idea
			if err := s.measures.Insert(tx, &m); err != nil {
				return err
			}
			return s.log.Add(tx, actor, "created", "measure", m.ID, m.Title)
		}
		old, err := s.measures.Get(tx, m.ID)
		if err != nil {
			return err
		}
		if err := changed(old.Meta, m.Version); err != nil {
			return err
		}
		if old.State == Checked || old.State == Rejected {
			return fault.Invalid("", "This measure is closed. Reopen it before you change it.")
		}
		m.State, m.DoneAt, m.Measured, m.Method = old.State, old.DoneAt, old.Measured, old.Method
		if err := s.measures.Update(tx, &m); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "measure", m.ID, fmt.Sprintf("%s, expected %v kWh a year for %v", m.Title, m.SaveKWh, m.Cost))
	})
	return m.ID, err
}

// moves lists the legal next states.
var moves = map[string][]string{
	Idea:     {Approved, Rejected},
	Approved: {Done, Rejected},
	Done:     {Checked, Approved},
	Checked:  {Done},
	Rejected: {Idea},
}

// Next lists the states that may follow.
func (m Measure) Next() []string { return moves[m.State] }

// MoveMeasure changes the state of a measure. Checked needs the measured
// saving and how it was found, Rejected needs a reason.
func (s *Service) MoveMeasure(actor string, id int64, state string, measured float64, text string) error {
	return s.db.Update(func(tx *store.Tx) error {
		m, err := s.measures.Get(tx, id)
		if err != nil {
			return err
		}
		legal := false
		for _, x := range moves[m.State] {
			legal = legal || x == state
		}
		if !legal {
			return fault.Invalid("", "A measure cannot go from %q to %q.", m.StateText(), MeasureLabel(state))
		}
		switch state {
		case Approved:
			if m.Owner == "" {
				return fault.Invalid("", "Name the person who carries the measure out before you approve it.")
			}
			m.DoneAt = time.Time{}
		case Done:
			if m.State == Approved {
				m.DoneAt = time.Now().UTC()
			}
			m.Measured, m.Method = 0, ""
		case Checked:
			if strings.TrimSpace(text) == "" {
				return fault.Invalid("", "Say how the saving was measured.")
			}
			m.Measured, m.Method = measured, text
		case Rejected:
			if strings.TrimSpace(text) == "" {
				return fault.Invalid("", "Give a reason for the rejection.")
			}
		}
		m.State = state
		if err := s.measures.Update(tx, &m); err != nil {
			return err
		}
		detail := m.Title
		if state == Checked {
			detail += fmt.Sprintf(": %v kWh a year", measured)
		}
		if text != "" {
			detail += ". " + text
		}
		return s.log.Add(tx, actor, strings.ToLower(MeasureLabel(state)), "measure", id, detail)
	})
}

// MeasureRow is a measure with its line and money values at today's price.
type MeasureRow struct {
	Measure
	Line  string
	Price float64 // price per kWh used for the values
}

// Value is the yearly saving in money.
func (r MeasureRow) Value() float64 { return r.Yearly() * r.Price }

// Payback is the number of years until the saving has paid the cost, or zero
// when it cannot be calculated.
func (r MeasureRow) Payback() float64 { return ratio(r.Cost, r.Value()) }

// MeasureList is the list of measures with its totals.
type MeasureList struct {
	Rows              []MeasureRow
	Open, Found       float64 // kWh a year: expected of open measures, measured of finished ones
	Late              int
	Price             float64
	OpenCost, OpenWin float64
}

// Measures lists saving measures: open ones first, the shortest payback first.
func (s *Service) Measures(state string, lineID int64) (out MeasureList, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		if t, ok := s.prices(tx).tariff(time.Now().Format(dayFormat)); ok {
			out.Price = t.Price
		}
		for _, m := range s.measures.List(tx, func(m Measure) bool {
			return (state == "" || m.State == state) && (lineID == 0 || m.LineID == lineID)
		}) {
			row := MeasureRow{Measure: m, Price: out.Price}
			if m.LineID != 0 {
				l, err := s.lines.Get(tx, m.LineID)
				if err != nil {
					return err
				}
				row.Line = l.Label()
			}
			switch m.State {
			case Checked:
				out.Found += m.Measured
			case Rejected:
			default:
				out.Open += m.SaveKWh
				out.OpenCost += m.Cost
				out.OpenWin += row.Value()
			}
			if m.Late() {
				out.Late++
			}
			out.Rows = append(out.Rows, row)
		}
		return nil
	})
	closed := func(m Measure) bool { return m.State == Checked || m.State == Rejected }
	sort.SliceStable(out.Rows, func(i, j int) bool {
		a, b := out.Rows[i], out.Rows[j]
		if closed(a.Measure) != closed(b.Measure) {
			return !closed(a.Measure)
		}
		if (a.Payback() > 0) != (b.Payback() > 0) {
			return a.Payback() > 0
		}
		return a.Payback() < b.Payback()
	})
	return out, err
}

// Measure returns one measure.
func (s *Service) Measure(id int64) (MeasureRow, error) {
	list, err := s.Measures("", 0)
	for _, r := range list.Rows {
		if r.ID == id {
			return r, nil
		}
	}
	if err == nil {
		err = store.ErrNotFound
	}
	return MeasureRow{}, err
}
