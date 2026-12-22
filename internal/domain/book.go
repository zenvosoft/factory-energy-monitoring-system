package domain

import (
	"math"
	"sort"
	"time"

	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/fault"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/store"
)

// book holds all readings of one meter while they are changed.
type book struct {
	meter Meter
	marks []Mark              // in time order
	rows  map[string]MeterDay // stored days
	dirty map[string]bool     // days to write
}

func utcDay(t int64) string { return time.Unix(t, 0).UTC().Format(dayFormat) }

func (s *Service) openBook(tx *store.Tx, m Meter) *book {
	b := &book{meter: m, rows: map[string]MeterDay{}, dirty: map[string]bool{}}
	days := s.days.List(tx, func(d MeterDay) bool { return d.MeterID == m.ID })
	sort.Slice(days, func(i, j int) bool { return days[i].Day < days[j].Day })
	for _, d := range days {
		b.rows[d.Day] = d
		b.marks = append(b.marks, d.Marks...)
	}
	return b
}

// save writes the changed days.
func (s *Service) save(tx *store.Tx, b *book) error {
	for day := range b.dirty {
		var marks []Mark
		start, _ := time.Parse(dayFormat, day)
		first := b.find(start.Unix())
		for _, m := range b.marks[first:] {
			if utcDay(m.T) != day {
				break
			}
			marks = append(marks, m)
		}
		row, exists := b.rows[day]
		row.MeterID, row.Day, row.Marks = b.meter.ID, day, marks
		var err error
		switch {
		case len(marks) == 0 && exists:
			err = s.days.Delete(tx, row.ID)
		case len(marks) == 0:
		case exists:
			err = s.days.Update(tx, &row)
		default:
			err = s.days.Insert(tx, &row)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// find returns the position of the first mark at or after t.
func (b *book) find(t int64) int {
	return sort.Search(len(b.marks), func(i int) bool { return b.marks[i].T >= t })
}

func (b *book) touch(i int) { b.dirty[utcDay(b.marks[i].T)] = true }

func (b *book) insert(i int, m Mark) {
	b.marks = append(b.marks, Mark{})
	copy(b.marks[i+1:], b.marks[i:])
	b.marks[i] = m
	b.touch(i)
}

func (b *book) remove(i int) {
	b.touch(i)
	b.marks = append(b.marks[:i], b.marks[i+1:]...)
}

func local(t int64) string { return time.Unix(t, 0).Local().Format("2 Jan 2006 15:04") }

func round(v float64, digits int) float64 {
	p := math.Pow(10, float64(digits))
	return math.Round(v*p) / p
}

// plausible refuses energy that the supply cannot have delivered. One step of
// the register is always allowed, because a register that shows whole steps
// can move right after a reading.
func (b *book) plausible(kwh float64, from, to int64, factor float64) error {
	hours := float64(to-from) / 3600
	if hours <= 0 || kwh <= b.meter.MaxKW*hours+factor {
		return nil
	}
	return fault.Invalid("value", "%s: this would be %v kWh since %s, an average of %v kW. The meter allows %v kW. Check the number.",
		b.meter.Code, round(kwh, 1), local(from), round(kwh/hours, 0), b.meter.MaxKW)
}

// add records a register value. It reports false when the same reading was
// already there. Readings may arrive late and out of order.
func (b *book) add(m Mark) (bool, error) {
	i := b.find(m.T)
	if i < len(b.marks) && b.marks[i].T == m.T {
		if b.marks[i].V == m.V {
			return false, nil
		}
		return false, fault.Invalid("value", "%s already has the reading %v at %s. Delete it first if it is wrong.", b.meter.Code, b.marks[i].V, local(m.T))
	}
	m.F, m.R, m.Start = b.meter.Factor, 0, false
	hasNext := i < len(b.marks) && !b.marks[i].Start
	if i == 0 {
		m.Start = true
		if len(b.marks) > 0 { // older history in front of the first reading
			n := b.marks[0]
			d := n.V - m.V
			if d < 0 {
				return false, fault.Invalid("value", "%s: the later reading %v at %s is lower.", b.meter.Code, n.V, local(n.T))
			}
			m.F = n.F
			if err := b.plausible(d*n.F, m.T, n.T, n.F); err != nil {
				return false, err
			}
			b.marks[0].Start = false
			b.touch(0)
		}
		b.insert(0, m)
		return true, nil
	}
	prev := b.marks[i-1]
	m.F = prev.F
	d := m.V - prev.V
	if hasNext {
		next := b.marks[i]
		total := next.V - prev.V + next.R
		if d < 0 && next.R > 0 {
			d += next.R
			m.R = next.R
		}
		if d < 0 || d > total+1e-9 {
			return false, fault.Invalid("value", "%s: %v does not fit between %v at %s and %v at %s.",
				b.meter.Code, m.V, prev.V, local(prev.T), next.V, local(next.T))
		}
		if err := b.plausible((total-d)*next.F, m.T, next.T, next.F); err != nil {
			return false, err
		}
	} else if d < 0 {
		r := b.meter.Rollover
		if r <= 0 || prev.V > r || m.V >= r || b.plausible((d+r)*m.F, prev.T, m.T, m.F) != nil {
			return false, fault.Invalid("value", "%s: %v is lower than the reading %v at %s. If the meter was replaced, record a meter change.",
				b.meter.Code, m.V, prev.V, local(prev.T))
		}
		d += r
		m.R = r
	}
	if err := b.plausible(d*m.F, prev.T, m.T, m.F); err != nil {
		return false, err
	}
	if hasNext && m.R > 0 {
		b.marks[i].R = 0
		b.touch(i)
	}
	b.insert(i, m)
	b.thin(i)
	return true, nil
}

// thin keeps at most the first and the last automatic reading of a slot, so
// that a gateway may send every few seconds. No energy is lost: the register
// value of the later reading contains it.
func (b *book) thin(i int) {
	const slot = int64(Slot / time.Second)
	if i != len(b.marks)-1 || i < 2 || b.marks[i].By != "" {
		return
	}
	p, pp := b.marks[i-1], b.marks[i-2]
	if p.T/slot != b.marks[i].T/slot || pp.T/slot != p.T/slot || p.Start || p.By != "" {
		return
	}
	b.marks[i].R += p.R
	b.remove(i - 1)
}

// addInterval records the energy of the time from start to end by moving a
// register of our own forward. Older intervals may fill a gap. Time that no
// interval covers stays unknown.
func (b *book) addInterval(start, end int64, kwh float64, by, note string) (bool, error) {
	if err := b.plausible(kwh, start, end, 0); err != nil {
		return false, err
	}
	// Clocks of senders drift by seconds: join intervals that nearly touch.
	near := min(60, (end-start)/10)
	i := b.find(end)
	if i > 0 && end > b.marks[i-1].T {
		if off := start - b.marks[i-1].T; max(off, -off) <= near {
			start = b.marks[i-1].T
		}
	}
	if i < len(b.marks) {
		next := b.marks[i]
		if next.T == end && !next.Start && math.Abs(next.V-b.marks[i-1].V-kwh) < 1e-6 {
			return false, nil // sent twice
		}
		if !next.Start {
			return false, fault.Invalid("at", "%s: the energy from %s to %s is already stored.", b.meter.Code, local(b.marks[i-1].T), local(next.T))
		}
		if next.T-end <= near {
			end = next.T
		}
	}
	total := 0.0
	if i > 0 {
		last := b.marks[i-1]
		if start < last.T {
			return false, fault.Invalid("at", "%s: the interval starts at %s, before the end of another one at %s.", b.meter.Code, local(start), local(last.T))
		}
		total = last.V
	}
	if i == 0 || start != b.marks[i-1].T {
		b.insert(i, Mark{T: start, V: total, F: 1, Start: true, By: by, Note: note})
		i++
	}
	total = round(total+kwh, 6)
	if i == len(b.marks) || b.marks[i].T != end {
		b.insert(i, Mark{T: end, V: total, F: 1, By: by, Note: note})
		return true, nil
	}
	// The interval closes the gap before the next one: join both runs.
	b.marks[i].Start = false
	shift := total - b.marks[i].V
	for j := i; j < len(b.marks) && !b.marks[j].Start; j++ {
		b.marks[j].V = round(b.marks[j].V+shift, 6)
		b.touch(j)
	}
	return true, nil
}

// deleteInterval makes the energy before mark i unknown again.
func (b *book) deleteInterval(i int) {
	if i+1 < len(b.marks) && !b.marks[i+1].Start {
		b.marks[i].Start = true
		b.touch(i)
	} else {
		b.remove(i)
	}
	if i > 0 && b.marks[i-1].Start && (i == len(b.marks) || b.marks[i].Start) {
		b.remove(i - 1)
	}
}

// replace records a meter change: the last value of the old register, if it
// could still be read, and the first value of the new one a second later.
func (b *book) replace(at int64, last *float64, first, factor float64, by, note string) error {
	if n := len(b.marks); n == 0 || b.marks[n-1].T >= at {
		return fault.Invalid("at", "A meter change must be later than every reading of the meter.")
	}
	if last != nil {
		if _, err := b.add(Mark{T: at, V: *last, By: by, Note: note}); err != nil {
			return err
		}
	}
	b.meter.Factor = factor
	b.insert(len(b.marks), Mark{T: at + 1, V: first, F: factor, Start: true, By: by, Note: note})
	return nil
}

// delete removes one reading and joins its neighbours.
func (b *book) delete(t int64) (Mark, error) {
	i := b.find(t)
	if i == len(b.marks) || b.marks[i].T != t {
		return Mark{}, store.ErrNotFound
	}
	m := b.marks[i]
	if b.meter.Type == TypeInterval {
		if m.Start {
			return m, fault.Invalid("", "This is the start of an interval. Delete the interval that follows it.")
		}
		b.deleteInterval(i)
		return m, nil
	}
	hasNext := i+1 < len(b.marks)
	switch {
	case !hasNext || b.marks[i+1].Start:
	case m.Start && i > 0:
		return m, fault.Invalid("", "This is the first reading after a meter change. Delete the later readings first.")
	case m.Start:
		b.marks[i+1].Start, b.marks[i+1].R = true, 0
		b.touch(i + 1)
	default:
		b.marks[i+1].R += m.R
		b.touch(i + 1)
	}
	b.remove(i)
	return m, nil
}

// refactor corrects the factor of all readings since the last meter change.
func (b *book) refactor(factor float64) {
	for i := len(b.marks) - 1; i >= 0; i-- {
		b.marks[i].F = factor
		b.touch(i)
		if b.marks[i].Start {
			return
		}
	}
}

// Load is the energy of one slot.
type Load struct {
	KWh    float64
	Spread float64       // part of KWh whose exact time is not known
	Known  time.Duration // time covered by readings
	Fine   time.Duration // time covered by readings close enough for a load value
}

func (l *Load) add(o Load) {
	l.KWh += o.KWh
	l.Spread += o.Spread
}

// spread divides the energy between readings over the slots of [from, to).
// from must be a slot boundary. Within a step the load is taken as constant.
func spread(marks []Mark, from, to time.Time, fine time.Duration) []Load {
	const slot = int64(Slot / time.Second)
	start, end := from.Unix(), to.Unix()
	out := make([]Load, (end-start+slot-1)/slot)
	for i := 1; i < len(marks); i++ {
		a, b := marks[i-1], marks[i]
		if b.Start || b.T <= start || a.T >= end || b.T <= a.T {
			continue
		}
		kwh := math.Max(0, (b.V-a.V+b.R)*b.F)
		isFine := time.Duration(b.T-a.T)*time.Second <= fine
		for t := max(a.T, start); t < min(b.T, end); {
			n := (t - start) / slot
			stop := min(start+(n+1)*slot, b.T, end)
			part := kwh * float64(stop-t) / float64(b.T-a.T)
			out[n].KWh += part
			out[n].Known += time.Duration(stop-t) * time.Second
			if isFine {
				out[n].Fine += time.Duration(stop-t) * time.Second
			} else {
				out[n].Spread += part
			}
			t = stop
		}
	}
	return out
}

// loads returns the slots of [from, to) for every wanted meter.
func (s *Service) loads(tx *store.Tx, from, to time.Time, fine time.Duration, want func(Meter) bool) map[int64][]Load {
	out := map[int64][]Load{}
	for id, marks := range s.marks(tx, from, to, want) {
		out[id] = spread(marks, from, to, fine)
	}
	return out
}

// marks returns the readings of the days that touch [from, to), and the one
// before and the one after them, in time order. One pass over the stored days
// serves all wanted meters.
func (s *Service) marks(tx *store.Tx, from, to time.Time, want func(Meter) bool) map[int64][]Mark {
	wanted := map[int64]bool{}
	for _, m := range s.meters.List(tx, want) {
		wanted[m.ID] = true
	}
	first, last := utcDay(from.Unix()), utcDay(to.Unix())
	byMeter := map[int64][]MeterDay{}
	before, after := map[int64]MeterDay{}, map[int64]MeterDay{}
	s.days.Count(tx, func(d MeterDay) bool {
		if !wanted[d.MeterID] {
			return false
		}
		switch {
		case d.Day < first:
			if d.Day > before[d.MeterID].Day {
				before[d.MeterID] = d
			}
		case d.Day > last:
			if x := after[d.MeterID].Day; x == "" || d.Day < x {
				after[d.MeterID] = d
			}
		default:
			byMeter[d.MeterID] = append(byMeter[d.MeterID], d)
		}
		return false
	})
	out := map[int64][]Mark{}
	for id := range wanted {
		days := byMeter[id]
		sort.Slice(days, func(i, j int) bool { return days[i].Day < days[j].Day })
		// The steps that cross the borders need their other end.
		var marks []Mark
		if d := before[id]; len(d.Marks) > 0 {
			marks = append(marks, d.Marks[len(d.Marks)-1])
		}
		for _, d := range days {
			marks = append(marks, d.Marks...)
		}
		if d := after[id]; len(d.Marks) > 0 {
			marks = append(marks, d.Marks[0])
		}
		out[id] = marks
	}
	return out
}
