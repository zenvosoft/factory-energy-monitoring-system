// Package handlers connects HTTP routes to the energy service.
package handlers

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/factory-energy-monitoring-system/internal/domain"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/auth"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/fault"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/web"
)

type handler struct{ svc *domain.Service }

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	h := &handler{svc: svc}

	app.Page("GET /dashboard", auth.Viewer, h.dashboard)
	app.Page("GET /report", auth.Viewer, h.report)
	app.Page("GET /report.csv", auth.Viewer, h.reportCSV)
	app.Page("GET /load", auth.Viewer, h.load)
	app.Page("GET /peaks", auth.Viewer, h.peaks)
	app.Page("GET /performance", auth.Viewer, h.performance)
	app.Page("GET /performance.csv", auth.Viewer, h.performanceCSV)
	app.Page("POST /lines/{id}/baseline", auth.Supervisor, h.baseline)

	app.Page("GET /measures", auth.Viewer, h.measureList)
	app.Page("GET /measures/new", auth.Operator, h.measureNew)
	app.Page("POST /measures/new", auth.Operator, h.measureSave)
	app.Page("GET /measures/{id}", auth.Viewer, h.measureShow)
	app.Page("GET /measures/{id}/edit", auth.Supervisor, h.measureEdit)
	app.Page("POST /measures/{id}/edit", auth.Supervisor, h.measureSave)
	app.Page("POST /measures/{id}/move", auth.Supervisor, h.measureMove)

	app.Page("GET /readings", auth.Viewer, h.readingList)
	app.Page("GET /readings.csv", auth.Viewer, h.readingCSV)
	app.Page("GET /readings/round", auth.Operator, h.roundForm)
	app.Page("POST /readings/round", auth.Operator, h.roundSave)
	app.Page("GET /readings/import", auth.Supervisor, h.importForm)
	app.Page("POST /readings/import", auth.Supervisor, h.importSave)
	app.Page("POST /meters/{id}/reading/delete", auth.Supervisor, h.readingDelete)
	app.Page("GET /output", auth.Viewer, h.outputList)
	app.Page("POST /output", auth.Operator, h.outputSave)
	app.Page("POST /output/{id}/delete", auth.Operator, h.outputDelete)

	app.Page("GET /meters", auth.Viewer, h.meterList)
	app.Page("GET /meters/new", auth.Supervisor, h.meterNew)
	app.Page("POST /meters/new", auth.Supervisor, h.meterSave)
	app.Page("GET /meters/{id}", auth.Viewer, h.meterShow)
	app.Page("GET /meters/{id}/edit", auth.Supervisor, h.meterEdit)
	app.Page("POST /meters/{id}/edit", auth.Supervisor, h.meterSave)
	app.Page("GET /meters/{id}/replace", auth.Supervisor, h.replaceForm)
	app.Page("POST /meters/{id}/replace", auth.Supervisor, h.replaceSave)

	app.Page("GET /lines", auth.Viewer, h.lineList)
	app.Page("GET /lines/new", auth.Supervisor, h.lineNew)
	app.Page("POST /lines/new", auth.Supervisor, h.lineSave)
	app.Page("GET /lines/{id}/edit", auth.Supervisor, h.lineEdit)
	app.Page("POST /lines/{id}/edit", auth.Supervisor, h.lineSave)
	app.Page("GET /shifts", auth.Supervisor, h.shiftList)
	app.Page("GET /shifts/new", auth.Supervisor, h.shiftNew)
	app.Page("POST /shifts/new", auth.Supervisor, h.shiftSave)
	app.Page("GET /shifts/{id}/edit", auth.Supervisor, h.shiftEdit)
	app.Page("POST /shifts/{id}/edit", auth.Supervisor, h.shiftSave)
	app.Page("GET /tariffs", auth.Supervisor, h.tariffList)
	app.Page("GET /tariffs/new", auth.Supervisor, h.tariffNew)
	app.Page("POST /tariffs/new", auth.Supervisor, h.tariffSave)
	app.Page("GET /tariffs/{id}", auth.Supervisor, h.tariffShow)
	app.Page("POST /tariffs/{id}", auth.Supervisor, h.tariffSave)
	app.Page("POST /tariffs/{id}/delete", auth.Supervisor, h.tariffDelete)
	app.Page("POST /tariffs/{id}/bands", auth.Supervisor, h.bandAdd)
	app.Page("POST /bands/{id}/delete", auth.Supervisor, h.bandDelete)
	app.Page("GET /settings", auth.Supervisor, h.settingsForm)
	app.Page("POST /settings", auth.Supervisor, h.settingsSave)

	h.registerAPI(app)
}

const dayFormat = "2006-01-02"

// formFault turns the errors of a small form into one message.
func formFault(f *web.Form) error {
	msgs := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		msgs = append(msgs, m)
	}
	sort.Strings(msgs)
	return fault.Invalid("", "%s", strings.Join(msgs, " "))
}

func queryForm(c *web.Ctx, names ...string) *web.Form {
	values := make(map[string]string, len(names))
	for _, n := range names {
		values[n] = c.Query(n)
	}
	return web.NewForm(values)
}

func today() time.Time {
	now := time.Now()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
}

// period reads the from and to days of a filter. Both days are included.
func period(f *web.Form, days int) (from, to time.Time) {
	from, to = f.Date("from", "From", false), f.Date("to", "To", false)
	if to.IsZero() {
		to = today()
	}
	if from.IsZero() {
		from = to.AddDate(0, 0, 1-days)
	}
	if to.Before(from) {
		f.Fail("to", "The end date is before the start date.")
		to = from
	}
	if from.Before(to.AddDate(-1, 0, 0)) {
		f.Fail("from", "Choose at most one year.")
		from = to.AddDate(-1, 0, 0)
	}
	f.Values.Set("from", web.FormatDate(from))
	f.Values.Set("to", web.FormatDate(to))
	return from, to
}

func (h *handler) lineOptions(activeOnly bool) ([]web.Option, error) {
	list, err := h.svc.Lines(activeOnly)
	out := make([]web.Option, 0, len(list))
	for _, l := range list {
		out = append(out, web.Option{Value: web.IDString(l.ID), Label: l.Label()})
	}
	return out, err
}

func (h *handler) meterOptions() ([]web.Option, error) {
	list, err := h.svc.Meters(false)
	out := make([]web.Option, 0, len(list))
	for _, m := range list {
		out = append(out, web.Option{Value: web.IDString(m.ID), Label: m.Label()})
	}
	return out, err
}

func rounded(v float64, digits int) string {
	p := math.Pow(10, float64(digits))
	return web.FormatFloat(math.Round(v*p) / p)
}

func (h *handler) dashboard(c *web.Ctx) error {
	o, err := h.svc.Overview()
	if err != nil {
		return err
	}
	r, err := h.svc.Report(o.Day, o.Day, 0)
	if err != nil {
		return err
	}
	week, err := h.svc.Report(o.Day.AddDate(0, 0, -13), o.Day, 0)
	if err != nil {
		return err
	}
	return c.Render("dashboard", "Today", struct {
		O           domain.Overview
		R           domain.Report
		Days        []web.Point
		HasMain     bool
		Currency    string
		StandbyDays int
	}{o, r, usePoints(week.Days), week.HasMain, o.Settings.Currency, domain.StandbyDays})
}

func usePoints(list []domain.Named) []web.Point {
	out := make([]web.Point, 0, len(list))
	for _, d := range list {
		text := rounded(d.KWh, 0) + " kWh"
		if d.Known == 0 {
			text = "no readings"
		}
		out = append(out, web.Point{Label: d.Label, Value: d.KWh, Text: text})
	}
	return out
}

type reportData struct {
	F        *web.Form
	Lines    []web.Option
	R        domain.Report
	Days     []web.Point
	Shares   []web.Point
	Currency string
	Export   string
}

func (h *handler) reportPage(c *web.Ctx) (reportData, error) {
	d := reportData{F: queryForm(c, "from", "to", "line"), Export: "/report.csv?" + c.R.URL.RawQuery}
	var err error
	if d.Lines, err = h.lineOptions(false); err != nil {
		return d, err
	}
	rules, err := h.svc.Settings()
	if err != nil {
		return d, err
	}
	d.Currency = rules.Currency
	from, to := period(d.F, 7)
	if d.R, err = h.svc.Report(from, to, d.F.ID("line", "Line", false)); err != nil {
		return d, err
	}
	d.Days = usePoints(d.R.Days)
	for _, r := range d.R.Lines {
		d.Shares = append(d.Shares, web.Point{Label: r.Label, Value: r.Total.KWh, Text: rounded(r.Total.KWh, 0) + " kWh"})
	}
	for _, r := range d.R.Shared {
		d.Shares = append(d.Shares, web.Point{Label: r.Label, Value: r.Total.KWh, Text: rounded(r.Total.KWh, 0) + " kWh"})
	}
	if d.R.HasMain && d.R.Rest > 0 {
		d.Shares = append(d.Shares, web.Point{Label: "Not metered", Value: d.R.Rest, Text: rounded(d.R.Rest, 0) + " kWh"})
	}
	sort.SliceStable(d.Shares, func(i, j int) bool { return d.Shares[i].Value > d.Shares[j].Value })
	return d, nil
}

func (h *handler) report(c *web.Ctx) error {
	d, err := h.reportPage(c)
	if err != nil {
		return err
	}
	return c.Render("report", "Lines and shifts", d)
}

func (h *handler) reportCSV(c *web.Ctx) error {
	d, err := h.reportPage(c)
	if err != nil {
		return err
	}
	var rows [][]string
	add := func(kind string, r domain.Row) {
		line := func(shift string, x domain.Cell) {
			qty, per := "", ""
			if x.HasQty {
				qty = web.FormatFloat(x.Qty)
				if x.Qty > 0 {
					per = rounded(x.PerUnit(), 4)
				}
			}
			rows = append(rows, []string{kind, r.Label, shift, rounded(x.KWh, 2), rounded(x.Cost, 2), rounded(x.CO2, 2),
				rounded(x.MeanKW(), 2), qty, r.Unit, per, rounded(x.Coverage(), 1), rounded(x.SpreadShare(), 1)})
		}
		for i, x := range r.Cells {
			line(d.R.Columns[i].Label, x)
		}
		line("Total", r.Total)
	}
	for _, r := range d.R.Lines {
		add("Line", r)
	}
	for _, r := range d.R.Shared {
		add("Shared", r)
	}
	if d.R.HasMain {
		add("Main", d.R.Main)
	}
	return c.CSV("energy-by-shift.csv", []string{"Kind", "Name", "Shift", "kWh", "Cost " + d.Currency, "CO2 kg", "Mean kW", "Output", "Unit",
		"kWh per unit", "Time with readings %", "Spread evenly %"}, rows)
}

// bar is one slot of the load curve in drawing units.
type bar struct {
	X, Y, W, H float64
	Class      string
	Title      string
}

type tick struct {
	Pos   float64
	Label string
}

const (
	chartW = 960.0
	chartH = 260.0
)

// niceTop rounds a maximum up to 1, 2, 2.5 or 5 times a power of ten.
func niceTop(v float64) float64 {
	if v <= 0 {
		return 1
	}
	p := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 2, 2.5, 5} {
		if v <= m*p {
			return m * p
		}
	}
	return 10 * p
}

func (h *handler) load(c *web.Ctx) error {
	f := queryForm(c, "date", "source", "compare")
	day := f.Date("date", "Day", false)
	if day.IsZero() {
		day = today()
		f.Values.Set("date", web.FormatDate(day))
	}
	lines, err := h.svc.Lines(false)
	if err != nil {
		return err
	}
	meters, err := h.svc.Meters(false)
	if err != nil {
		return err
	}
	sources := []web.Option{{Value: "main", Label: "Main supply"}}
	for _, l := range lines {
		sources = append(sources, web.Option{Value: "l" + web.IDString(l.ID), Label: "Line " + l.Label()})
	}
	for _, m := range meters {
		sources = append(sources, web.Option{Value: "m" + web.IDString(m.ID), Label: "Meter " + m.Label()})
	}
	if f.Get("source") == "" {
		f.Values.Set("source", "main")
	}
	source := f.Choice("source", "Source", sources, true)
	var lineID, meterID int64
	if len(source) > 1 {
		id, _ := strconv.ParseInt(source[1:], 10, 64)
		switch source[0] {
		case 'l':
			lineID = id
		case 'm':
			if source != "main" {
				meterID = id
			}
		}
	}
	curve, err := h.svc.Curve(day, lineID, meterID)
	if err != nil {
		return err
	}
	top := curve.Peak
	for i := range curve.Slots {
		top = max(top, curve.KW(i))
	}
	d := struct {
		F        *web.Form
		Sources  []web.Option
		Curve    domain.Curve
		Bars     []bar
		Compare  string // points of the second line
		Other    domain.Curve
		HasOther bool
		Hours    []tick
		Levels   []tick
		W, H     float64
		Previous string
		Next     string
		Currency string
	}{F: f, Sources: sources, Curve: curve, W: chartW, H: chartH}
	if x := f.Date("compare", "Compare with", false); !x.IsZero() {
		if d.Other, err = h.svc.Curve(x, lineID, meterID); err != nil {
			return err
		}
		d.HasOther = true
		for i := range d.Other.Slots {
			top = max(top, d.Other.KW(i))
		}
	}
	top = niceTop(top)
	step := chartW / float64(len(curve.Slots))
	for i, s := range curve.Slots {
		if s.Known == 0 {
			continue
		}
		at := curve.Day.Add(time.Duration(i) * domain.Slot)
		x := bar{X: float64(i) * step, W: step - 1, H: curve.KW(i) / top * chartH}
		x.Y = chartH - x.H
		x.Title = at.Format("15:04") + ": " + rounded(curve.KW(i), 1) + " kW"
		if s.Fine < domain.Slot {
			x.Class = "spread"
			x.Title += ", exact time not known"
		}
		d.Bars = append(d.Bars, x)
	}
	if d.HasOther {
		var b strings.Builder
		step := chartW / float64(len(d.Other.Slots))
		for i, s := range d.Other.Slots {
			if s.Known > 0 {
				b.WriteString(strconv.FormatFloat((float64(i)+.5)*step, 'f', 1, 64) + "," + strconv.FormatFloat(chartH-d.Other.KW(i)/top*chartH, 'f', 1, 64) + " ")
			}
		}
		d.Compare = b.String()
	}
	for i := 0; i < len(curve.Slots); i++ {
		if at := curve.Day.Add(time.Duration(i) * domain.Slot); at.Minute() == 0 && at.Hour()%3 == 0 {
			d.Hours = append(d.Hours, tick{float64(i) * step, at.Format("15:04")})
		}
	}
	for i := 1; i <= 4; i++ {
		d.Levels = append(d.Levels, tick{chartH - chartH*float64(i)/4, rounded(top*float64(i)/4, 2) + " kW"})
	}
	link := func(t time.Time) string {
		return "/load?date=" + web.FormatDate(t) + "&source=" + source + "&compare=" + f.Get("compare")
	}
	d.Previous = link(day.AddDate(0, 0, -1))
	if day.Before(today()) {
		d.Next = link(day.AddDate(0, 0, 1))
	}
	rules, err := h.svc.Settings()
	if err != nil {
		return err
	}
	d.Currency = rules.Currency
	return c.Render("load", "Load curve", d)
}

func (h *handler) peaks(c *web.Ctx) error {
	f := queryForm(c, "month")
	month := f.Date("month", "Month", false)
	if month.IsZero() {
		month = today()
	}
	month = time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.Local)
	f.Values.Set("month", web.FormatDate(month))
	r, err := h.svc.Peaks(month)
	if err != nil {
		return err
	}
	rules, err := h.svc.Settings()
	if err != nil {
		return err
	}
	next := ""
	if n := month.AddDate(0, 1, 0); !n.After(today()) {
		next = "/peaks?month=" + web.FormatDate(n)
	}
	return c.Render("peaks", "Demand peaks", struct {
		F              *web.Form
		R              domain.PeakReport
		Month          time.Time
		Previous, Next string
		Currency       string
	}{f, r, month, "/peaks?month=" + web.FormatDate(month.AddDate(0, -1, 0)), next, rules.Currency})
}

type dot struct {
	X, Y  float64
	Title string
}

type performanceData struct {
	F         *web.Form
	Lines     []web.Option
	P         domain.Performance
	Shown     []domain.Point
	Pager     web.Pager
	Dots      []dot
	Line      [4]float64 // baseline in the drawing
	HasLine   bool
	TopQty    float64
	TopKWh    float64
	Sum       string // points of the running total
	SumZero   float64
	SumTop    float64
	Currency  string
	Export    string
	W, H      float64
	MinPoints int
}

func (h *handler) performancePage(c *web.Ctx) (performanceData, error) {
	d := performanceData{F: queryForm(c, "from", "to", "line"), Export: "/performance.csv?" + c.R.URL.RawQuery, W: 460, H: 260}
	var err error
	if d.Lines, err = h.lineOptions(false); err != nil {
		return d, err
	}
	rules, err := h.svc.Settings()
	if err != nil {
		return d, err
	}
	d.Currency = rules.Currency
	if d.F.Get("line") == "" && len(d.Lines) > 0 {
		d.F.Values.Set("line", d.Lines[0].Value)
	}
	from, to := period(d.F, 30)
	id := d.F.ID("line", "Line", false)
	if id == 0 {
		return d, nil
	}
	if d.P, err = h.svc.Performance(id, from, to); err != nil {
		return d, err
	}
	for _, p := range d.P.Points {
		d.TopQty = max(d.TopQty, p.Qty)
		d.TopKWh = max(d.TopKWh, p.KWh, p.Expected)
		d.SumTop = max(d.SumTop, math.Abs(p.Sum))
	}
	d.TopQty, d.TopKWh, d.SumTop = niceTop(d.TopQty), niceTop(d.TopKWh), niceTop(d.SumTop)
	x := func(qty float64) float64 { return qty / d.TopQty * d.W }
	y := func(kwh float64) float64 { return d.H - kwh/d.TopKWh*d.H }
	var sum strings.Builder
	d.SumZero = d.H / 2
	for i, p := range d.P.Points {
		d.Dots = append(d.Dots, dot{x(p.Qty), y(p.KWh), p.Day + " " + p.Shift + ": " + web.FormatFloat(p.Qty) + " " + d.P.Line.Unit + ", " + rounded(p.KWh, 1) + " kWh"})
		px := d.W / 2
		if n := len(d.P.Points); n > 1 {
			px = float64(i) / float64(n-1) * d.W
		}
		sum.WriteString(strconv.FormatFloat(px, 'f', 1, 64) + "," + strconv.FormatFloat(d.H/2-p.Sum/d.SumTop*d.H/2, 'f', 1, 64) + " ")
	}
	d.Sum = sum.String()
	if d.P.HasBase {
		d.HasLine = true
		d.Line = [4]float64{0, y(d.P.Baseline.Base), d.W, y(d.P.Baseline.Expected(d.TopQty))}
	}
	return d, nil
}

func (h *handler) performance(c *web.Ctx) error {
	d, err := h.performancePage(c)
	if err != nil {
		return err
	}
	list := make([]domain.Point, 0, len(d.P.Points))
	for i := len(d.P.Points) - 1; i >= 0; i-- {
		list = append(list, d.P.Points[i])
	}
	d.Shown, d.Pager = web.Paginate(c, list, 30)
	return c.Render("performance", "Energy per unit", d)
}

func (h *handler) performanceCSV(c *web.Ctx) error {
	d, err := h.performancePage(c)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(d.P.Points))
	for _, p := range d.P.Points {
		per, exp, diff, sum := "", "", "", ""
		if p.Qty > 0 {
			per = rounded(p.PerUnit(), 4)
		}
		if d.P.HasBase {
			exp, diff, sum = rounded(p.Expected, 2), rounded(p.Diff(), 2), rounded(p.Sum, 2)
		}
		rows = append(rows, []string{d.P.Line.Code, p.Day, p.Shift, web.FormatFloat(p.Qty), d.P.Line.Unit, rounded(p.KWh, 2), rounded(p.Cost, 2), per, exp, diff, sum})
	}
	return c.CSV("energy-per-unit.csv", []string{"Line", "Day", "Shift", "Output", "Unit", "kWh", "Cost " + d.Currency, "kWh per unit", "Expected kWh", "Difference kWh", "Running total kWh"}, rows)
}

func (h *handler) baseline(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	from, to := period(f, 30)
	if !f.OK() {
		return formFault(f)
	}
	if err := h.svc.SaveBaseline(c.Actor(), id, from, to); err != nil {
		return err
	}
	return c.Redirect("/performance?line="+web.IDString(id)+"&from="+web.FormatDate(from)+"&to="+web.FormatDate(to), "ok", "Baseline saved. Later shifts are compared with it.")
}
