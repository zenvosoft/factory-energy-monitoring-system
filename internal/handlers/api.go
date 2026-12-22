package handlers

import (
	"math"
	"net/http"
	"time"

	"zenvosoft.com/factory-energy-monitoring-system/internal/domain"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/auth"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/fault"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/web"
)

func (h *handler) registerAPI(app *web.App) {
	app.API("POST /api/v1/readings", auth.Operator, h.apiReading)
	app.API("POST /api/v1/intervals", auth.Operator, h.apiInterval)
	app.API("POST /api/v1/output", auth.Operator, h.apiOutput)
	app.API("GET /api/v1/meters", auth.Viewer, h.apiMeters)
	app.API("GET /api/v1/report", auth.Viewer, h.apiReport)
}

// apiReading receives a register value.
func (h *handler) apiReading(c *web.Ctx) error {
	var in struct {
		Meter   string    `json:"meter"`
		Reading *float64  `json:"reading"`
		At      time.Time `json:"at"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if in.Reading == nil {
		return fault.Invalid("", "reading is missing.")
	}
	added, err := h.svc.Receive(in.Meter, *in.Reading, in.At)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"meter": in.Meter, "added": added})
}

// apiInterval receives the energy used in the minutes before at.
func (h *handler) apiInterval(c *web.Ctx) error {
	in := struct {
		Meter   string    `json:"meter"`
		KWh     *float64  `json:"kwh"`
		Minutes float64   `json:"minutes"`
		At      time.Time `json:"at"`
	}{Minutes: 15}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if in.KWh == nil {
		return fault.Invalid("", "kwh is missing.")
	}
	added, err := h.svc.ReceiveInterval(in.Meter, *in.KWh, in.Minutes, in.At)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"meter": in.Meter, "added": added})
}

// apiOutput receives what a line made in a shift. A second call for the same
// shift replaces the first one.
func (h *handler) apiOutput(c *web.Ctx) error {
	var in struct {
		Line  string   `json:"line"`
		Day   string   `json:"day"`
		Shift string   `json:"shift"`
		Qty   *float64 `json:"qty"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if in.Qty == nil {
		return fault.Invalid("", "qty is missing.")
	}
	line, err := h.svc.LineByCode(in.Line)
	if err != nil {
		return err
	}
	shift, err := h.svc.ShiftFor(in.Shift, in.Day)
	if err != nil {
		return err
	}
	replaced, err := h.svc.SaveOutput(c.Actor(), domain.Output{LineID: line.ID, ShiftID: shift.ID, Day: in.Day, Qty: *in.Qty})
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"line": line.Code, "day": in.Day, "shift": shift.Name, "qty": *in.Qty, "replaced": replaced})
}

func optional(v float64, known bool) *float64 {
	if !known {
		return nil
	}
	v = math.Round(v*1000) / 1000
	return &v
}

// apiMeters returns every meter in use with its latest reading.
func (h *handler) apiMeters(c *web.Ctx) error {
	list, err := h.svc.MeterViews(true)
	if err != nil {
		return err
	}
	type row struct {
		Meter   string     `json:"meter"`
		Name    string     `json:"name"`
		Kind    string     `json:"kind"`
		Line    string     `json:"line"`
		Reading *float64   `json:"reading"`
		At      *time.Time `json:"at"`
		KW      *float64   `json:"kw"` // null without two recent readings
		Silent  bool       `json:"silent"`
	}
	out := make([]row, 0, len(list))
	for _, m := range list {
		r := row{Meter: m.Code, Name: m.Name, Kind: m.Kind, Line: m.Line, Reading: optional(m.Last.V, m.Has), KW: optional(m.KW, m.HasKW), Silent: m.Silent}
		if m.Has {
			at := m.Last.At()
			r.At = &at
		}
		out = append(out, r)
	}
	return c.JSON(http.StatusOK, map[string]any{"meters": out})
}

// apiReport returns the energy by line and shift. Both days are included.
func (h *handler) apiReport(c *web.Ctx) error {
	f := queryForm(c, "from", "to")
	from, to := period(f, 1)
	if !f.OK() {
		return formFault(f)
	}
	r, err := h.svc.Report(from, to, 0)
	if err != nil {
		return err
	}
	type cell struct {
		Shift    string   `json:"shift"`
		KWh      *float64 `json:"kwh"` // null without readings
		Cost     *float64 `json:"cost"`
		Output   *float64 `json:"output"`
		PerUnit  *float64 `json:"kwh_per_unit"`
		Coverage *float64 `json:"coverage_percent"`
	}
	type row struct {
		Name   string `json:"name"`
		Unit   string `json:"unit,omitempty"`
		Shifts []cell `json:"shifts"`
		Total  cell   `json:"total"`
	}
	toCell := func(name string, x domain.Cell) cell {
		known := x.Known > 0
		return cell{name, optional(x.KWh, known), optional(x.Cost, known), optional(x.Qty, x.HasQty), optional(x.PerUnit(), known && x.Qty > 0), optional(x.Coverage(), x.Time > 0)}
	}
	toRow := func(x domain.Row) row {
		out := row{Name: x.Label, Unit: x.Unit, Total: toCell("", x.Total)}
		for i, v := range x.Cells {
			out.Shifts = append(out.Shifts, toCell(r.Columns[i].Label, v))
		}
		return out
	}
	rows := func(list []domain.Row) []row {
		out := make([]row, 0, len(list))
		for _, x := range list {
			out = append(out, toRow(x))
		}
		return out
	}
	body := map[string]any{"from": web.FormatDate(from), "to": web.FormatDate(to), "currency": h.currency(),
		"lines": rows(r.Lines), "shared": rows(r.Shared), "main": nil, "not_metered_kwh": nil}
	if r.HasMain {
		body["main"] = toRow(r.Main)
		body["not_metered_kwh"] = optional(r.Rest, true)
	}
	return c.JSON(http.StatusOK, body)
}
