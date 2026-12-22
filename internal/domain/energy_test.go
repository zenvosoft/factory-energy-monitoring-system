package domain

import (
	"math"
	"testing"
	"time"
)

func at(hour, minute int) int64 {
	return time.Date(2026, 3, 10, hour, minute, 0, 0, time.UTC).Unix()
}

func newBook(m Meter) *book {
	return &book{meter: m, rows: map[string]MeterDay{}, dirty: map[string]bool{}}
}

func mustAdd(t *testing.T, b *book, sec int64, v float64) {
	t.Helper()
	if added, err := b.add(Mark{T: sec, V: v}); err != nil || !added {
		t.Fatalf("add %v: added %v, %v", v, added, err)
	}
}

func total(marks []Mark) float64 {
	sum := 0.0
	for i := 1; i < len(marks); i++ {
		if !marks[i].Start {
			sum += (marks[i].V - marks[i-1].V + marks[i].R) * marks[i].F
		}
	}
	return sum
}

func near(t *testing.T, what string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-6 {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func TestReadingsOutOfOrder(t *testing.T) {
	b := newBook(Meter{Code: "M", Factor: 40, MaxKW: 1000})
	mustAdd(t, b, at(6, 0), 100)
	mustAdd(t, b, at(14, 0), 180)
	mustAdd(t, b, at(10, 0), 150)
	mustAdd(t, b, at(2, 0), 90) // older history in front
	near(t, "energy", total(b.marks), 90*40)
	if !b.marks[0].Start || b.marks[1].Start {
		t.Error("only the oldest reading may be the first one")
	}
	for name, m := range map[string]Mark{
		"above the next":  {T: at(11, 0), V: 190},
		"below the last":  {T: at(11, 0), V: 140},
		"other value":     {T: at(10, 0), V: 151},
		"typing error":    {T: at(15, 0), V: 1800},
		"lower than last": {T: at(15, 0), V: 170},
	} {
		if _, err := b.add(m); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if added, err := b.add(Mark{T: at(10, 0), V: 150}); added || err != nil {
		t.Errorf("a repeated reading must be ignored: %v %v", added, err)
	}
}

func TestRollover(t *testing.T) {
	b := newBook(Meter{Code: "M", Factor: 1, MaxKW: 100, Rollover: 1000000})
	mustAdd(t, b, at(6, 0), 999950)
	mustAdd(t, b, at(8, 0), 30)
	near(t, "over the end", total(b.marks), 80)
	mustAdd(t, b, at(7, 0), 999990) // before the rollover
	near(t, "after a late reading", total(b.marks), 80)
	mustAdd(t, b, at(7, 30), 10) // after it: the step moves to this reading
	near(t, "after a second late reading", total(b.marks), 80)
	if _, err := b.delete(at(7, 30)); err != nil {
		t.Fatal(err)
	}
	near(t, "after a deletion", total(b.marks), 80)
	if _, err := b.add(Mark{T: at(9, 0), V: 5}); err == nil {
		t.Error("a lower value that is no rollover must be refused")
	}
}

func TestReplaceAndDelete(t *testing.T) {
	b := newBook(Meter{Code: "M", Factor: 1, MaxKW: 100})
	mustAdd(t, b, at(6, 0), 500)
	last := 540.0
	if err := b.replace(at(8, 0), &last, 0, 10, "eng", ""); err != nil {
		t.Fatal(err)
	}
	mustAdd(t, b, at(9, 0), 5)
	near(t, "old and new meter", total(b.marks), 40+50)
	if _, err := b.delete(at(8, 0) + 1); err == nil {
		t.Error("the first reading of the new meter must stay while others follow")
	}
	b.refactor(20)
	near(t, "factor since the change", total(b.marks), 40+100)
}

func TestThinKeepsEnergy(t *testing.T) {
	b := newBook(Meter{Code: "M", Factor: 1, MaxKW: 5000})
	for i := int64(0); i <= 120; i++ {
		mustAdd(t, b, at(6, 0)+i*30, 1000+float64(i))
	}
	near(t, "energy", total(b.marks), 120)
	if len(b.marks) > 10 {
		t.Errorf("one hour keeps %d readings, expected at most two in a slot", len(b.marks))
	}
}

func TestIntervals(t *testing.T) {
	b := newBook(Meter{Code: "M", Type: TypeInterval, Factor: 1, MaxKW: 100})
	step := func(end int64, kwh float64) (bool, error) { return b.addInterval(end-900, end, kwh, "", "") }
	if added, err := step(at(6, 15), 10); !added || err != nil {
		t.Fatal(added, err)
	}
	if added, err := step(at(6, 30)+3, 20); !added || err != nil {
		t.Fatal("a drifting clock must be accepted", err)
	}
	if added, err := step(at(6, 30)+3, 20); added || err != nil {
		t.Error("a repeated interval must be ignored")
	}
	if _, err := step(at(6, 35), 5); err == nil {
		t.Error("an overlap must be refused")
	}
	if _, err := step(at(7, 0), 30); err == nil {
		t.Error("30 kWh in 15 minutes need 120 kW, more than the meter allows")
	}
	if _, err := step(at(8, 0), 5); err != nil {
		t.Fatal(err)
	}
	near(t, "energy", total(b.marks), 35)
	out := spread(b.marks, time.Unix(at(6, 0), 0), time.Unix(at(8, 0), 0), 30*time.Minute)
	if out[3].Known != 0 || out[7].Known != Slot {
		t.Errorf("the gap must stay unknown: %v %v", out[3].Known, out[7].Known)
	}
	for _, end := range []int64{at(7, 0), at(7, 45), at(7, 15), at(5, 0), at(7, 30)} { // fill the gap from older data
		if added, err := step(end, 2); !added || err != nil {
			t.Fatalf("older interval: %v %v", added, err)
		}
	}
	near(t, "energy with older intervals", total(b.marks), 45)
	if _, err := step(at(7, 40), 1); err == nil {
		t.Error("stored time must not be counted twice")
	}
	if _, err := b.delete(at(7, 15)); err != nil {
		t.Fatal(err)
	}
	near(t, "energy after a deletion in the middle", total(b.marks), 43)
	if _, err := step(at(7, 15), 6); err != nil {
		t.Fatal(err)
	}
	near(t, "energy after a correction", total(b.marks), 49)
}

func TestSpread(t *testing.T) {
	marks := []Mark{{T: at(5, 50), V: 0, F: 1, Start: true}, {T: at(6, 10), V: 20, F: 1}, {T: at(8, 10), V: 140, F: 1}}
	out := spread(marks, time.Unix(at(6, 0), 0), time.Unix(at(9, 0), 0), 30*time.Minute)
	near(t, "first slot", out[0].KWh, 10+5) // 10 of 20 min at 60 kW, 5 min at 60 kW
	near(t, "part spread", out[0].Spread, 5)
	near(t, "full slot", out[1].KWh, 15)
	if out[0].Fine != 10*time.Minute || out[1].Fine != 0 || out[11].Known != 0 {
		t.Errorf("wrong cover: %+v %+v %+v", out[0], out[1], out[11])
	}
	sum := 0.0
	for _, l := range out {
		sum += l.KWh
	}
	near(t, "sum without the time before six", sum, 130)
}

func TestCalendarNightShift(t *testing.T) {
	night := Shift{Name: "Night", Start: 22 * 60, Length: 480, Days: 62} // Monday to Friday
	night.ID = 3
	rules := defaults()
	from := time.Date(2026, 3, 9, 0, 0, 0, 0, time.Local) // a Monday
	c := newCalendar([]Shift{night}, rules, from, from.AddDate(0, 0, 7))
	for _, x := range []struct {
		day, hour, minute int
		want              string
		shift             int64
	}{
		{10, 2, 0, "2026-03-09", 3},
		{10, 5, 45, "2026-03-09", 3},
		{10, 6, 0, "2026-03-10", 0},
		{14, 3, 0, "2026-03-13", 3},
		{15, 3, 0, "2026-03-14", 0},
		{9, 3, 0, "2026-03-08", 0},
	} {
		day, id := c.at(time.Date(2026, 3, x.day, x.hour, x.minute, 0, 0, time.Local))
		if day != x.want || id != x.shift {
			t.Errorf("%d March %02d:%02d: got %s shift %d, want %s shift %d", x.day, x.hour, x.minute, day, id, x.want, x.shift)
		}
	}
}

func TestOverlap(t *testing.T) {
	early := Shift{Start: 360, Length: 480, Days: 62}
	late := Shift{Start: 840, Length: 480, Days: 62}
	saturday := Shift{Start: 1320, Length: 720, Days: 1 << 6} // to Sunday 10:00
	sunday := Shift{Start: 540, Length: 60, Days: 1}
	if overlap(early, late) || !overlap(early, Shift{Start: 825, Length: 60, Days: 2}) || !overlap(saturday, sunday) {
		t.Error("overlaps are not found correctly")
	}
}

func TestPrices(t *testing.T) {
	a, b := Tariff{From: "2026-01-01", Price: .20}, Tariff{From: "2026-07-01", Price: .30}
	a.ID, b.ID = 1, 2
	p := prices{tariffs: []Tariff{a, b}, bands: map[int64][]Band{2: {{Name: "Night", Start: 1320, Length: 480, Days: 62, Price: .10}}}}
	for _, x := range []struct {
		at   time.Time
		want float64
		ok   bool
	}{
		{time.Date(2025, 12, 31, 23, 0, 0, 0, time.Local), 0, false},
		{time.Date(2026, 6, 30, 23, 0, 0, 0, time.Local), .20, true},
		{time.Date(2026, 7, 6, 23, 0, 0, 0, time.Local), .10, true},  // Monday night
		{time.Date(2026, 7, 11, 5, 0, 0, 0, time.Local), .10, true},  // Saturday, began on Friday
		{time.Date(2026, 7, 11, 23, 0, 0, 0, time.Local), .30, true}, // Saturday night
	} {
		got, _, _, ok := p.at(x.at)
		if got != x.want || ok != x.ok {
			t.Errorf("%v: got %v %v, want %v %v", x.at, got, ok, x.want, x.ok)
		}
	}
}

func TestFit(t *testing.T) {
	points := []Point{{Qty: 100, KWh: 250}, {Qty: 200, KWh: 300}, {Qty: 300, KWh: 350}}
	base, slope, r2, ok := fit(points)
	if !ok {
		t.Fatal("no fit")
	}
	near(t, "base", base, 200)
	near(t, "slope", slope, .5)
	near(t, "r2", r2, 1)
	if _, _, _, ok := fit([]Point{{Qty: 5, KWh: 1}, {Qty: 5, KWh: 2}}); ok {
		t.Error("equal output cannot give a line")
	}
}
