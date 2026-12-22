// Command factory-energy-monitoring-system shows how much electricity each
// line uses in each shift, what it costs and when the peaks occur.
package main

import (
	"log"

	"zenvosoft.com/factory-energy-monitoring-system/internal/domain"
	"zenvosoft.com/factory-energy-monitoring-system/internal/handlers"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/auth"
	"zenvosoft.com/factory-energy-monitoring-system/internal/platform/web"
	"zenvosoft.com/factory-energy-monitoring-system/ui"
)

func main() {
	app, err := web.New(web.Config{
		Name:    "Factory Energy Monitoring System",
		Tagline: "Track power use by line and shift",
		Accent:  "#15616d",
		Port:    8031,
		RoleNames: map[string]string{
			auth.Viewer:     "Viewer",
			auth.Operator:   "Shift leader",
			auth.Supervisor: "Energy manager",
		},
		Nav: []web.NavItem{
			{Label: "Today", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Lines and shifts", Path: "/report", Role: auth.Viewer},
			{Label: "Load curve", Path: "/load", Role: auth.Viewer},
			{Label: "Demand peaks", Path: "/peaks", Role: auth.Viewer},
			{Label: "Energy per unit", Path: "/performance", Role: auth.Viewer},
			{Label: "Savings", Path: "/measures", Role: auth.Viewer},
			{Label: "Meter readings", Path: "/readings", Role: auth.Viewer},
			{Label: "Shift output", Path: "/output", Role: auth.Viewer},
			{Label: "Meters", Path: "/meters", Role: auth.Viewer},
			{Label: "Lines", Path: "/lines", Role: auth.Viewer},
			{Label: "Shifts", Path: "/shifts", Role: auth.Supervisor},
			{Label: "Tariffs", Path: "/tariffs", Role: auth.Supervisor},
			{Label: "Settings", Path: "/settings", Role: auth.Supervisor},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		log.Fatal(err)
	}
	handlers.Register(app, domain.New(app.DB, app.Audit))
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
