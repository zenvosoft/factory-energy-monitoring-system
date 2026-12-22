package handlers

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/factory-energy-monitoring-system/internal/domain"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/web"
)

// --- lines ---

func (h *handler) lineList(c *web.Ctx) error {
	all, err := h.svc.Lines(false)
	if err != nil {
		return err
	}
	meters, err := h.svc.Meters(true)
	if err != nil {
		return err
	}
	count := map[int64]int{}
	for _, m := range meters {
		count[m.LineID]++
	}
	type row struct {
		domain.Line
		Meters int
	}
	q := strings.ToLower(c.Query("q"))
	var list []row
	for _, l := range all {
		if strings.Contains(strings.ToLower(l.Label()), q) {
			list = append(list, row{l, count[l.ID]})
		}
	}
	rows, pager := web.Paginate(c, list, 50)
	return c.Render("lines", "Lines", struct {
		Q     string
		Rows  []row
		Pager web.Pager
	}{c.Query("q"), rows, pager})
}

type idForm struct {
	F  *web.Form
	ID int64
}

func (h *handler) lineNew(c *web.Ctx) error {
	return c.Render("line_form", "Add line", idForm{web.NewForm(map[string]string{"unit": "pcs", "standby_kw": "0"}), 0})
}

func (h *handler) lineEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	l, err := h.svc.Line(id)
	if err != nil {
		return err
	}
	return c.Render("line_form", "Edit "+l.Code, idForm{web.NewForm(map[string]string{"version": web.IDString(l.Version), "code": l.Code,
		"name": l.Name, "unit": l.Unit, "standby_kw": web.FormatFloat(l.StandbyKW), "active": web.Checked(l.Active)}), id})
}

func (h *handler) lineSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	l := domain.Line{
		Code:      f.Text("code", "Code", 30, true),
		Name:      f.Text("name", "Name", 80, false),
		Unit:      f.Text("unit", "Unit of the output", 15, true),
		StandbyKW: f.Float("standby_kw", "Accepted load outside shifts", 0, 1e6, false),
		Active:    f.Bool("active"),
	}
	l.ID, l.Version = id, f.Int("version", "Version", 0, 1<<60, false)
	if f.OK() {
		_, err := h.svc.SaveLine(c.Actor(), l)
		if err == nil {
			return c.Redirect("/lines", "ok", "Line saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("line_form", "Line", idForm{f, id})
}

// --- times of the week ---

type dayField struct{ Name, Label string }

var dayFields = func() []dayField {
	var out []dayField
	for _, d := range domain.Weekdays {
		out = append(out, dayField{"day_" + strconv.Itoa(int(d)), d.String()})
	}
	return out
}()

// weekTime reads start, end and weekdays. An end at or before the start is on
// the next day.
func weekTime(f *web.Form) (start, length, days int) {
	read := func(name, label string) int {
		v, ok := domain.ParseClock(f.Text(name, label, 5, true))
		if !ok {
			f.Fail(name, label+" must be a time such as 06:00.")
		}
		return v
	}
	start = read("start", "Start")
	length = read("end", "End") - start
	if length <= 0 {
		length += 1440
	}
	for _, d := range domain.Weekdays {
		if f.Bool("day_" + strconv.Itoa(int(d))) {
			days |= 1 << uint(d)
		}
	}
	return start, length, days
}

func weekValues(start, length, days int) map[string]string {
	out := map[string]string{"start": domain.ClockText(start), "end": domain.ClockText((start + length) % 1440)}
	for _, d := range domain.Weekdays {
		out["day_"+strconv.Itoa(int(d))] = web.Checked(days&(1<<uint(d)) != 0)
	}
	return out
}

// --- shifts ---

type shiftForm struct {
	F    *web.Form
	ID   int64
	Days []dayField
}

func (h *handler) shiftList(c *web.Ctx) error {
	list, err := h.svc.Shifts()
	if err != nil {
		return err
	}
	return c.Render("shifts", "Shifts", struct {
		Rows  []domain.Shift
		Today string
	}{list, time.Now().Format(dayFormat)})
}

func (h *handler) shiftNew(c *web.Ctx) error {
	return c.Render("shift_form", "Add shift", shiftForm{web.NewForm(weekValues(360, 480, 62)), 0, dayFields})
}

func (h *handler) shiftEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	s, err := h.svc.Shift(id)
	if err != nil {
		return err
	}
	v := weekValues(s.Start, s.Length, s.Days)
	v["version"], v["name"], v["from"], v["until"] = web.IDString(s.Version), s.Name, s.From, s.Until
	return c.Render("shift_form", "Edit shift", shiftForm{web.NewForm(v), id, dayFields})
}

func (h *handler) shiftSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	s := domain.Shift{
		Name:  f.Text("name", "Name", 40, true),
		From:  web.FormatDate(f.Date("from", "First day", false)),
		Until: web.FormatDate(f.Date("until", "Last day", false)),
	}
	s.Start, s.Length, s.Days = weekTime(f)
	s.ID, s.Version = id, f.Int("version", "Version", 0, 1<<60, false)
	if f.OK() {
		_, err := h.svc.SaveShift(c.Actor(), s)
		if err == nil {
			return c.Redirect("/shifts", "ok", "Shift saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("shift_form", "Shift", shiftForm{f, id, dayFields})
}

// --- tariffs ---

func (h *handler) tariffList(c *web.Ctx) error {
	list, err := h.svc.Tariffs()
	if err != nil {
		return err
	}
	return c.Render("tariffs", "Tariffs", struct {
		Rows     []domain.TariffView
		Currency string
	}{list, h.currency()})
}

type tariffForm struct {
	F        *web.Form
	B        *web.Form
	T        domain.TariffView
	Days     []dayField
	Currency string
}

// Week is the part of the page that chooses the time of a new price.
func (d tariffForm) Week() shiftForm { return shiftForm{F: d.B, Days: d.Days} }

func (h *handler) tariffNew(c *web.Ctx) error {
	return c.Render("tariff_form", "Add tariff", tariffForm{F: web.NewForm(map[string]string{"from": web.FormatDate(today())}), Currency: h.currency()})
}

func (h *handler) tariffPage(id int64) (tariffForm, error) {
	d := tariffForm{Days: dayFields, Currency: h.currency()}
	var err error
	if d.T, err = h.svc.Tariff(id); err != nil {
		return d, err
	}
	t := d.T
	d.F = web.NewForm(map[string]string{"version": web.IDString(t.Version), "name": t.Name, "from": t.From, "price": web.FormatFloat(t.Price),
		"peak_price": web.FormatFloat(t.PeakPrice), "co2": web.FormatFloat(t.CO2)})
	d.B = web.NewForm(weekValues(480, 720, 62))
	return d, nil
}

func (h *handler) tariffShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d, err := h.tariffPage(id)
	if err != nil {
		return err
	}
	return c.Render("tariff_form", d.T.Name, d)
}

func (h *handler) tariffSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	t := domain.Tariff{
		Name:      f.Text("name", "Name", 60, true),
		From:      web.FormatDate(f.Date("from", "First day", true)),
		Price:     f.Float("price", "Price per kWh", 0, 1e4, true),
		PeakPrice: f.Float("peak_price", "Price per kW", 0, 1e5, false),
		CO2:       f.Float("co2", "CO2", 0, 5, false),
	}
	t.ID, t.Version = id, f.Int("version", "Version", 0, 1<<60, false)
	if f.OK() {
		id, err := h.svc.SaveTariff(c.Actor(), t)
		if err == nil {
			return c.Redirect("/tariffs/"+web.IDString(id), "ok", "Tariff saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d := tariffForm{Currency: h.currency()}
	if id != 0 {
		if d, err = h.tariffPage(id); err != nil {
			return err
		}
	}
	d.F = f
	return c.RenderInvalid("tariff_form", "Tariff", d)
}

func (h *handler) tariffDelete(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := h.svc.DeleteTariff(c.Actor(), id); err != nil {
		return err
	}
	return c.Redirect("/tariffs", "ok", "Tariff deleted.")
}

func (h *handler) bandAdd(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	b := domain.Band{TariffID: id, Name: f.Text("name", "Name", 40, true), Price: f.Float("price", "Price per kWh", 0, 1e4, true)}
	b.Start, b.Length, b.Days = weekTime(f)
	if f.OK() {
		err := h.svc.AddBand(c.Actor(), b)
		if err == nil {
			return c.Redirect("/tariffs/"+web.IDString(id), "ok", "Price time added.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := h.tariffPage(id)
	if err != nil {
		return err
	}
	d.B = f
	return c.RenderInvalid("tariff_form", d.T.Name, d)
}

func (h *handler) bandDelete(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	tariffID, err := h.svc.DeleteBand(c.Actor(), id)
	if err != nil {
		return err
	}
	return c.Redirect("/tariffs/"+web.IDString(tariffID), "ok", "Price time removed.")
}

// --- settings ---

var demandOptions = []web.Option{{Value: "15", Label: "15 minutes"}, {Value: "30", Label: "30 minutes"}, {Value: "60", Label: "60 minutes"}}

type settingsData struct {
	F       *web.Form
	Windows []web.Option
}

func (h *handler) settingsForm(c *web.Ctx) error {
	v, err := h.svc.Settings()
	if err != nil {
		return err
	}
	return c.Render("settings", "Settings", settingsData{web.NewForm(map[string]string{
		"site": v.Site, "currency": v.Currency, "day_start": domain.ClockText(v.DayStart), "limit_kw": web.FormatFloat(v.LimitKW),
		"warn_pct": web.FormatFloat(v.WarnPct), "demand_min": fmt.Sprint(v.DemandMin), "fine_min": fmt.Sprint(v.FineMin)}), demandOptions})
}

func (h *handler) settingsSave(c *web.Ctx) error {
	f := c.Form()
	v := domain.Settings{
		Site:     f.Text("site", "Site name", 80, false),
		Currency: f.Text("currency", "Currency", 5, true),
		LimitKW:  f.Float("limit_kw", "Agreed demand", 0, 1e6, false),
		WarnPct:  f.Float("warn_pct", "Warning", 1, 100, true),
		FineMin:  f.Int("fine_min", "Longest time between readings", 5, 120, true),
	}
	v.DemandMin, _ = strconv.ParseInt(f.Choice("demand_min", "Demand time", demandOptions, true), 10, 64)
	var ok bool
	if v.DayStart, ok = domain.ParseClock(f.Text("day_start", "Start of the factory day", 5, true)); !ok {
		f.Fail("day_start", "The start of the factory day must be a time such as 06:00.")
	}
	if f.OK() {
		err := h.svc.SaveSettings(c.Actor(), v)
		if err == nil {
			return c.Redirect("/settings", "ok", "Saved. All reports use the new settings, also for past days.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("settings", "Settings", settingsData{f, demandOptions})
}
