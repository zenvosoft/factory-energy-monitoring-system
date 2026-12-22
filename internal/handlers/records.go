package handlers

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/factory-energy-monitoring-system/internal/domain"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/fault"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/web"
)

// --- readings ---

type readingData struct {
	F      *web.Form
	Meters []web.Option
	Rows   []domain.ReadingRow
	Pager  web.Pager
	Export string
}

func (h *handler) readingRows(c *web.Ctx) (readingData, error) {
	d := readingData{F: queryForm(c, "from", "to", "meter", "hand"), Export: "/readings.csv?" + c.R.URL.RawQuery}
	var err error
	if d.Meters, err = h.meterOptions(); err != nil {
		return d, err
	}
	from, to := period(d.F, 2)
	d.Rows, err = h.svc.Readings(domain.ReadingFilter{From: from, To: to.AddDate(0, 0, 1), MeterID: d.F.ID("meter", "Meter", false), HandOnly: d.F.Bool("hand")})
	return d, err
}

func (h *handler) readingList(c *web.Ctx) error {
	d, err := h.readingRows(c)
	if err != nil {
		return err
	}
	d.Rows, d.Pager = web.Paginate(c, d.Rows, 50)
	return c.Render("readings", "Meter readings", d)
}

func (h *handler) readingCSV(c *web.Ctx) error {
	d, err := h.readingRows(c)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(d.Rows))
	for _, r := range d.Rows {
		kwh, kw := "", ""
		if r.Hours > 0 {
			kwh, kw = rounded(r.KWh, 3), rounded(r.KW(), 2)
		}
		rows = append(rows, []string{r.Meter.Code, r.At().Local().Format("2006-01-02 15:04:05"), web.FormatFloat(r.V), kwh, kw, r.By, r.Note})
	}
	return c.CSV("readings.csv", []string{"meter", "time", "reading", "kWh since last", "mean kW", "read by", "note"}, rows)
}

type roundData struct {
	F      *web.Form
	Meters []domain.MeterView
}

func (h *handler) roundMeters() ([]domain.MeterView, error) {
	all, err := h.svc.MeterViews(true)
	var out []domain.MeterView
	for _, m := range all {
		if m.Type == domain.TypeRegister {
			out = append(out, m)
		}
	}
	return out, err
}

func (h *handler) roundForm(c *web.Ctx) error {
	list, err := h.roundMeters()
	if err != nil {
		return err
	}
	return c.Render("round", "Enter readings", roundData{web.NewForm(map[string]string{"at": web.FormatDateTime(time.Now())}), list})
}

func (h *handler) roundSave(c *web.Ctx) error {
	list, err := h.roundMeters()
	if err != nil {
		return err
	}
	f := c.Form()
	at := f.DateTime("at", "Time of the readings", true)
	note := f.Text("note", "Note", 200, false)
	var entries []domain.Entry
	for _, m := range list {
		name := "r_" + web.IDString(m.ID)
		if f.Get(name) == "" {
			continue
		}
		entries = append(entries, domain.Entry{MeterID: m.ID, Value: f.Float(name, m.Code, 0, 1e12, false)})
	}
	if f.OK() {
		err := h.svc.AddReadings(c.Actor(), at, entries, note)
		if err == nil {
			return c.Redirect("/readings", "ok", fmt.Sprintf("%d readings saved.", len(entries)))
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("round", "Enter readings", roundData{f, list})
}

func (h *handler) importForm(c *web.Ctx) error {
	return c.Render("import", "Import readings", struct{ F *web.Form }{web.NewForm(map[string]string{"minutes": "15"})})
}

func (h *handler) importSave(c *web.Ctx) error {
	f := c.Form()
	minutes := f.Int("minutes", "Length of the intervals", 1, 1440, false)
	text := f.Get("lines")
	if raw, err := c.Upload("file"); err == nil && len(raw) > 0 {
		text = string(raw)
	}
	if f.OK() {
		res, err := h.svc.Import(c.Actor(), text, minutes)
		if err == nil {
			return c.Redirect("/readings", "ok", fmt.Sprintf("%d lines read, %d new readings for %s, %d were already stored.",
				res.Rows, res.Added, strings.Join(res.Meters, ", "), res.Repeated))
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("import", "Import readings", struct{ F *web.Form }{f})
}

func (h *handler) readingDelete(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	t := f.Int("t", "Reading", 1, 1<<40, true)
	reason := f.Text("reason", "Reason", 200, true)
	if !f.OK() {
		return formFault(f)
	}
	if err := h.svc.DeleteReading(c.Actor(), id, t, reason); err != nil {
		return err
	}
	return c.Redirect("/meters/"+web.IDString(id), "ok", "Reading deleted. The energy was calculated again from the readings around it.")
}

// --- output ---

type outputData struct {
	F      *web.Form // entry
	Q      *web.Form // filter
	Lines  []web.Option
	All    []web.Option
	Shifts []web.Option
	Rows   []domain.OutputRow
	Pager  web.Pager
}

func (h *handler) outputPage(c *web.Ctx, f *web.Form) (outputData, error) {
	d := outputData{F: f, Q: queryForm(c, "from", "to", "line")}
	var err error
	if d.Lines, err = h.lineOptions(true); err != nil {
		return d, err
	}
	if d.All, err = h.lineOptions(false); err != nil {
		return d, err
	}
	if d.Shifts, err = h.shiftOptions(); err != nil {
		return d, err
	}
	from, to := period(d.Q, 14)
	rows, err := h.svc.Outputs(from.Format(dayFormat), to.Format(dayFormat), d.Q.ID("line", "Line", false))
	d.Rows, d.Pager = web.Paginate(c, rows, 50)
	return d, err
}

func (h *handler) shiftOptions() ([]web.Option, error) {
	list, err := h.svc.Shifts()
	out := make([]web.Option, 0, len(list))
	for _, s := range list {
		label := s.Name + " (" + s.Hours() + ")"
		if s.Until != "" {
			label += " until " + s.Until
		}
		out = append(out, web.Option{Value: web.IDString(s.ID), Label: label})
	}
	return out, err
}

func (h *handler) outputList(c *web.Ctx) error {
	d, err := h.outputPage(c, web.NewForm(map[string]string{"day": web.FormatDate(today())}))
	if err != nil {
		return err
	}
	return c.Render("output", "Shift output", d)
}

func (h *handler) outputSave(c *web.Ctx) error {
	f := c.Form()
	o := domain.Output{
		Day:     web.FormatDate(f.Date("day", "Factory day", true)),
		LineID:  f.ID("line_id", "Line", true),
		ShiftID: f.ID("shift_id", "Shift", true),
		Qty:     f.Float("qty", "Output", 0, 1e12, true),
	}
	if f.OK() {
		replaced, err := h.svc.SaveOutput(c.Actor(), o)
		if err == nil {
			msg := "Output saved."
			if replaced {
				msg = "The output of this shift was corrected."
			}
			return c.Redirect("/output", "ok", msg)
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := h.outputPage(c, f)
	if err != nil {
		return err
	}
	return c.RenderInvalid("output", "Shift output", d)
}

func (h *handler) outputDelete(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := h.svc.DeleteOutput(c.Actor(), id); err != nil {
		return err
	}
	return c.Redirect("/output", "ok", "Output deleted.")
}

// --- measures ---

var stateOptions = func() []web.Option {
	var out []web.Option
	for _, s := range domain.MeasureStates {
		out = append(out, web.Option{Value: s, Label: domain.MeasureLabel(s)})
	}
	return out
}()

func (h *handler) currency() string {
	v, err := h.svc.Settings()
	if err != nil {
		return ""
	}
	return v.Currency
}

func (h *handler) measureList(c *web.Ctx) error {
	f := queryForm(c, "state", "line")
	lines, err := h.lineOptions(false)
	if err != nil {
		return err
	}
	list, err := h.svc.Measures(f.Choice("state", "State", stateOptions, false), f.ID("line", "Line", false))
	if err != nil {
		return err
	}
	rows, pager := web.Paginate(c, list.Rows, 50)
	return c.Render("measures", "Savings", struct {
		F        *web.Form
		Lines    []web.Option
		States   []web.Option
		L        domain.MeasureList
		Rows     []domain.MeasureRow
		Pager    web.Pager
		Currency string
	}{f, lines, stateOptions, list, rows, pager, h.currency()})
}

type measureForm struct {
	F        *web.Form
	ID       int64
	Lines    []web.Option
	Currency string
}

func (h *handler) measureNew(c *web.Ctx) error {
	lines, err := h.lineOptions(true)
	if err != nil {
		return err
	}
	return c.Render("measure_form", "Add saving measure", measureForm{web.NewForm(nil), 0, lines, h.currency()})
}

func (h *handler) measureEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	m, err := h.svc.Measure(id)
	if err != nil {
		return err
	}
	lines, err := h.lineOptions(false)
	if err != nil {
		return err
	}
	return c.Render("measure_form", "Edit saving measure", measureForm{web.NewForm(map[string]string{
		"version": web.IDString(m.Version), "title": m.Title, "line_id": web.IDString(m.LineID), "owner": m.Owner, "due": m.Due,
		"save_kwh": web.FormatFloat(m.SaveKWh), "cost": web.FormatFloat(m.Cost), "note": m.Note}), id, lines, h.currency()})
}

// pathID reads the optional record number of forms that add and edit.
func pathID(c *web.Ctx) (int64, error) {
	if c.R.PathValue("id") == "" {
		return 0, nil
	}
	return c.PathID()
}

func (h *handler) measureSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	m := domain.Measure{
		Title:   f.Text("title", "Measure", 120, true),
		LineID:  f.ID("line_id", "Line", false),
		Owner:   f.Text("owner", "Responsible", 80, false),
		Due:     web.FormatDate(f.Date("due", "Finish by", false)),
		SaveKWh: f.Float("save_kwh", "Expected saving", 0, 1e9, true),
		Cost:    f.Float("cost", "Cost", 0, 1e9, false),
		Note:    f.Text("note", "Note", 2000, false),
	}
	m.ID, m.Version = id, f.Int("version", "Version", 0, 1<<60, false)
	if f.OK() {
		id, err := h.svc.SaveMeasure(c.Actor(), m)
		if err == nil {
			return c.Redirect("/measures/"+web.IDString(id), "ok", "Measure saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	lines, err := h.lineOptions(id == 0)
	if err != nil {
		return err
	}
	return c.RenderInvalid("measure_form", "Saving measure", measureForm{f, id, lines, h.currency()})
}

func (h *handler) measureShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	m, err := h.svc.Measure(id)
	if err != nil {
		return err
	}
	history, err := h.svc.History("measure", id)
	if err != nil {
		return err
	}
	next := map[string]bool{}
	for _, s := range m.Next() {
		next[s] = true
	}
	return c.Render("measure", m.Title, struct {
		M        domain.MeasureRow
		Next     map[string]bool
		History  any
		Currency string
	}{m, next, history, h.currency()})
}

func (h *handler) measureMove(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	state := f.Choice("state", "State", stateOptions, true)
	measured := f.Float("measured", "Measured saving", -1e9, 1e9, state == domain.Checked)
	text := f.Text("text", "Explanation", 500, false)
	if !f.OK() {
		return formFault(f)
	}
	if err := h.svc.MoveMeasure(c.Actor(), id, state, measured, text); err != nil {
		return err
	}
	return c.Redirect("/measures/"+web.IDString(id), "ok", "State: "+domain.MeasureLabel(state)+".")
}

// --- meters ---

func (h *handler) meterList(c *web.Ctx) error {
	all, err := h.svc.MeterViews(false)
	if err != nil {
		return err
	}
	q := strings.ToLower(c.Query("q"))
	var list []domain.MeterView
	for _, m := range all {
		if strings.Contains(strings.ToLower(m.Label()+" "+m.Line+" "+m.KindText()), q) {
			list = append(list, m)
		}
	}
	rows, pager := web.Paginate(c, list, 50)
	return c.Render("meters", "Meters", struct {
		Q     string
		Rows  []domain.MeterView
		Pager web.Pager
	}{c.Query("q"), rows, pager})
}

func (h *handler) meterShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	all, err := h.svc.MeterViews(false)
	if err != nil {
		return err
	}
	var m domain.MeterView
	for _, x := range all {
		if x.ID == id {
			m = x
		}
	}
	if m.ID == 0 {
		_, err := h.svc.Meter(id)
		return err
	}
	now := time.Now()
	rows, err := h.svc.Readings(domain.ReadingFilter{From: now.AddDate(-20, 0, 0), To: now.AddDate(0, 0, 1), MeterID: id})
	if err != nil {
		return err
	}
	rows, pager := web.Paginate(c, rows, 30)
	history, err := h.svc.History("meter", id)
	if err != nil {
		return err
	}
	return c.Render("meter", m.Label(), struct {
		M       domain.MeterView
		Rows    []domain.ReadingRow
		Pager   web.Pager
		History any
	}{m, rows, pager, history})
}

var kindOptions = []web.Option{
	{Value: domain.KindMain, Label: "Main supply: what the factory buys"},
	{Value: domain.KindLine, Label: "Line: one line or a part of it"},
	{Value: domain.KindShared, Label: "Shared services: compressed air, cooling, light"},
}

var typeOptions = []web.Option{
	{Value: domain.TypeRegister, Label: "Register that only counts up"},
	{Value: domain.TypeInterval, Label: "Energy of intervals, such as pulses or a supplier file"},
}

type meterForm struct {
	F     *web.Form
	ID    int64
	Lines []web.Option
	Kinds []web.Option
	Types []web.Option
}

func (h *handler) newMeterForm(f *web.Form, id int64) (meterForm, error) {
	lines, err := h.lineOptions(true)
	return meterForm{f, id, lines, kindOptions, typeOptions}, err
}

func (h *handler) meterNew(c *web.Ctx) error {
	d, err := h.newMeterForm(web.NewForm(map[string]string{"kind": domain.KindLine, "type": domain.TypeRegister, "factor": "1", "silence_min": "0", "active": "on"}), 0)
	if err != nil {
		return err
	}
	return c.Render("meter_form", "Add meter", d)
}

func (h *handler) meterEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	m, err := h.svc.Meter(id)
	if err != nil {
		return err
	}
	roll := ""
	if m.Rollover > 0 {
		roll = web.FormatFloat(m.Rollover)
	}
	d, err := h.newMeterForm(web.NewForm(map[string]string{
		"version": web.IDString(m.Version), "code": m.Code, "name": m.Name, "kind": m.Kind, "line_id": web.IDString(m.LineID), "type": m.Type,
		"factor": web.FormatFloat(m.Factor), "rollover": roll, "max_kw": web.FormatFloat(m.MaxKW),
		"silence_min": strconv.FormatInt(m.SilenceMin, 10), "active": web.Checked(m.Active)}), id)
	if err != nil {
		return err
	}
	return c.Render("meter_form", "Edit "+m.Code, d)
}

func (h *handler) meterSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	m := domain.Meter{
		Code:       f.Text("code", "Code", 30, true),
		Name:       f.Text("name", "Name", 80, false),
		Kind:       f.Choice("kind", "Measures", kindOptions, true),
		LineID:     f.ID("line_id", "Line", false),
		Type:       f.Choice("type", "Reports", typeOptions, true),
		Factor:     f.Float("factor", "Factor", 0, 1e6, false),
		Rollover:   f.Float("rollover", "Register starts again at", 0, 1e12, false),
		MaxKW:      f.Float("max_kw", "Highest possible load", 0, 1e6, true),
		SilenceMin: f.Int("silence_min", "Longest time without a reading", 0, 100000, false),
		Active:     f.Bool("active"),
	}
	m.ID, m.Version = id, f.Int("version", "Version", 0, 1<<60, false)
	if f.OK() {
		id, err := h.svc.SaveMeter(c.Actor(), m)
		if err == nil {
			return c.Redirect("/meters/"+web.IDString(id), "ok", "Meter saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := h.newMeterForm(f, id)
	if err != nil {
		return err
	}
	return c.RenderInvalid("meter_form", "Meter", d)
}

type replaceData struct {
	F *web.Form
	M domain.Meter
}

func (h *handler) replaceMeter(c *web.Ctx) (domain.Meter, error) {
	id, err := c.PathID()
	if err != nil {
		return domain.Meter{}, err
	}
	m, err := h.svc.Meter(id)
	if err == nil && m.Type != domain.TypeRegister {
		err = fault.Invalid("", "Meter %s has no register, so nothing needs to be recorded when it is changed.", m.Code)
	}
	return m, err
}

func (h *handler) replaceForm(c *web.Ctx) error {
	m, err := h.replaceMeter(c)
	if err != nil {
		return err
	}
	roll := ""
	if m.Rollover > 0 {
		roll = web.FormatFloat(m.Rollover)
	}
	return c.Render("replace", "Meter change", replaceData{web.NewForm(map[string]string{
		"at": web.FormatDateTime(time.Now()), "first": "0", "factor": web.FormatFloat(m.Factor), "rollover": roll}), m})
}

func (h *handler) replaceSave(c *web.Ctx) error {
	m, err := h.replaceMeter(c)
	if err != nil {
		return err
	}
	f := c.Form()
	at := f.DateTime("at", "Time of the change", true)
	var last *float64
	if f.Get("last") != "" {
		v := f.Float("last", "Last value of the old meter", 0, 1e12, false)
		last = &v
	}
	first := f.Float("first", "First value of the new meter", 0, 1e12, true)
	factor := f.Float("factor", "Factor", 0, 1e6, true)
	roll := f.Float("rollover", "Register starts again at", 0, 1e12, false)
	note := f.Text("note", "Note", 200, false)
	if f.OK() {
		err := h.svc.Replace(c.Actor(), m.ID, at, last, first, factor, roll, note)
		if err == nil {
			return c.Redirect("/meters/"+web.IDString(m.ID), "ok", "Meter change recorded.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("replace", "Meter change", replaceData{f, m})
}
