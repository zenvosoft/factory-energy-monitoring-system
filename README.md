# Factory Energy Monitoring System

Shows how much electricity every production line uses in every shift, what it costs, what is used while nobody works, and which lines cause the demand peaks. Readings come from the JSON API, from CSV files or from a person with a notepad.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by an automated run through its
pages, forms and API with test data, plus unit tests for late readings, rollover, meter changes, intervals, night
shifts, prices and the baseline calculation. No real meter, gateway or supplier file was connected. It has not been
used in production: compare its totals with your electricity bill before you rely on them.

## Features

- **Line by shift table** with kWh, cost, output and kWh per unit for any period, and CSV export. Night shifts stay in one piece across midnight.
- **Not metered** energy: main supply minus all other meters.
- **Used outside shifts**: what each line draws while no shift works, with the cost for a year, and a warning when it is more than you accept.
- **Load curve** of the main supply, a line or a meter, with a second day for comparison.
- **Demand peaks** of a month against the agreed limit, with the shift and the lines that caused each peak.
- **Energy per unit** with a baseline: expected kWh from the output, difference for each shift and running total.
- **Savings list** from idea to measured result, with payback.
- **Readings that survive the real world**: late and repeated readings, registers that start again at zero, meter changes, transformer factors, and refusal of values that the supply could not have delivered.
- **Tariffs** with a first day and special price times, so past reports keep their old prices.
- **Honest gaps**: missing time is shown as missing, and energy between distant readings is marked as spread evenly.

## Set up

1. **Settings**: currency, start of the factory day, agreed demand, and the time over which your supplier averages the demand.
2. **Shifts**: times on a quarter of an hour, and weekdays. Shifts may not overlap.
3. **Tariffs**: price per kWh, special price times, price per kW and CO₂ factor.
4. **Lines** with the unit of their output.
5. **Meters**: the main supply, one or more for each line, and shared services such as compressed air. Set the factor and the highest load that is possible.
6. Send readings through the API, import files, or enter them on the page “Enter readings”.

If you read meters by hand, read them when a shift starts or ends. Then the split between shifts is exact.

## Rules and formulas

- Energy between two readings = (reading − reading before + rollover) × factor. It is divided evenly over the time between them, in steps of 15 minutes.
- A reading is refused when it is lower than the one before (unless the register can have started again), higher than a later one, in the future, or when it would need more than the highest possible load.
- A factor corrected on the meter page applies to all readings since the last meter change. A meter change keeps the old factor for the old readings.
- Cost = kWh of each 15 minutes × the price in force at that time. The price for peak demand is shown on the peaks page only.
- CO₂ = kWh × factor of the tariff in force.
- kWh per unit in a report = all energy of the line, also outside shifts, ÷ output.
- Demand = energy of a window of 15, 30 or 60 minutes ÷ its length, for all main meters together. Only windows with close readings of every main meter count.
- A shift belongs to the factory day on which it starts.
- Baseline: expected kWh = base + slope × output, by least squares from at least 6 finished shifts whose readings cover 98% of the time. r² says how much of the variation the output explains.
- Saved = expected − measured kWh since the first day shown.
- Payback = cost ÷ (kWh a year × today's normal price).
- Yearly cost outside shifts = cost of the last 7 days ÷ 7 × 365.

<!-- included -->
## Included in the application

- Setup page that creates the first administrator with a one-time code from the console
- Users with four roles, password change and an administrator page to manage them
- API tokens with their own role, which can be revoked at any time
- Audit trail of changes, with who, when and what
- Download of a backup of all records from the browser
- Pages that adapt to phones, tablets and wide screens, and a print layout
- One program file with all pages inside: no database server, no Node.js, no Docker, no third-party packages
<!-- /included -->

## Run

Needs Go 1.24 or later and nothing else.

    go run .

Open http://127.0.0.1:8031 and enter the setup code printed in the terminal. Then follow the steps on the start page.

| Variable | Default | Meaning |
|---|---|---|
| `ADDR` | `127.0.0.1:8031` | listen address |
| `DATA_DIR` | `data` | data folder; one running copy per folder |
| `TLS_CERT`, `TLS_KEY` | – | serve HTTPS |
| `COOKIE_SECURE` | – | set to `true` behind an HTTPS proxy |

Run the unit tests with `go test ./...`

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Today | `/dashboard` | Viewer |
| Lines and shifts | `/report` | Viewer |
| Load curve | `/load` | Viewer |
| Demand peaks | `/peaks` | Viewer |
| Energy per unit | `/performance` | Viewer |
| Savings | `/measures` | Viewer |
| Meter readings | `/readings` | Viewer |
| Shift output | `/output` | Viewer |
| Meters | `/meters` | Viewer |
| Lines | `/lines` | Viewer |
| Shifts | `/shifts` | Energy manager |
| Tariffs | `/tariffs` | Energy manager |
| Settings | `/settings` | Energy manager |
| Users | `/admin/users` | Administrator |
| API tokens | `/admin/tokens` | Administrator |
| Audit trail | `/admin/audit` | Administrator |
| Download backup | `/admin/backup` | Administrator |
| Public start page | `/` | none |
| Health check | `/healthz` | none |
<!-- /pages -->

## Roles

| Role | Can do |
|---|---|
| Viewer | see all reports, meters and readings |
| Shift leader | also enter readings and shift output, propose savings; the role for tokens that send readings |
| Energy manager | also meters, lines, shifts, tariffs, settings, imports, deletion of readings, baselines, decisions on savings |
| Administrator | also users, API tokens, audit trail, backup |

## API

Create a token under API tokens.

    TOKEN=...
    BASE=http://127.0.0.1:8031/api/v1

    # register value, as the meter shows it. at is optional
    curl -X POST $BASE/readings -H "Authorization: Bearer $TOKEN" \
      -d '{"meter":"M-L1","reading":48210.5,"at":"2026-12-22T06:00:00Z"}'
    {"added":true,"meter":"M-L1"}

    # energy of the 15 minutes that end at "at", for meters that report intervals
    curl -X POST $BASE/intervals -H "Authorization: Bearer $TOKEN" \
      -d '{"meter":"M-AIR","kwh":7.25,"minutes":15,"at":"2026-12-22T06:15:00Z"}'

    # output of a shift; a second call replaces the first
    curl -X POST $BASE/output -H "Authorization: Bearer $TOKEN" \
      -d '{"line":"L1","day":"2026-12-21","shift":"Early","qty":4200}'

    # latest reading and load of every meter, energy by line and shift
    curl $BASE/meters -H "Authorization: Bearer $TOKEN"
    curl "$BASE/report?from=2026-12-15&to=2026-12-21" -H "Authorization: Bearer $TOKEN"

Send readings every 1 to 15 minutes. A gateway that lost the network can send its stored readings later in any order, and may repeat them. At most the first and the last automatic reading of each quarter of an hour are kept; no energy is lost by this.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| POST | `/api/v1/readings` | Shift leader |
| POST | `/api/v1/intervals` | Shift leader |
| POST | `/api/v1/output` | Shift leader |
| GET | `/api/v1/meters` | Viewer |
| GET | `/api/v1/report` | Viewer |
<!-- /endpoints -->

## CSV files

    meter,time,reading
    M-L1,2026-12-21 06:00,48210
    M-L1,2026-12-21 14:00,48655

Use the column `kwh` instead of `reading` for the energy of intervals that end at `time`. Comma, semicolon and tab work as separators. With semicolon or tab, a decimal comma is accepted. Times without a zone are local. One wrong line stops the whole import, and nothing is stored.

## Limits

- No Modbus, M-Bus, S0 pulse or OPC UA driver. A gateway or script has to read the meter and call the API.
- Electricity only. Gas, compressed air volume, heat and reactive power are not covered.
- The meters of lines and shared services must not feed each other, otherwise their energy counts twice.
- No solar or other own production, and no feed-in.
- Cost is an estimate for comparison. Fixed charges, taxes per month and rounding rules of your contract are not included. The meter of the supplier decides the bill.
- CO₂ factors and prices are your own input. Check the factor with your supplier or national agency.
- The baseline knows the output only, not the weather or the product mix. This application supports energy management, but makes no claim of conformity with ISO 50001 or any other standard.
- Changed shift times also apply to past days. Give the old shift a last day and add a new one instead.
- In the hour when the clocks go back, CSV times without a zone are ambiguous. Send times with a zone.
- No email or SMS messages. Warnings appear on the start page.
- All readings are held in memory. How many meters and years one computer can serve was not measured.

<!-- zenvosoft -->
## Data and security

- Data is stored in the data folder. Every change is written to disk before it is confirmed, and replayed after a crash.
- Passwords are stored as salted PBKDF2-SHA256 hashes with 600,000 rounds. API tokens are stored as hashes only.
- Sign-in is blocked for a few minutes after repeated wrong passwords, and sessions end after 12 hours.
- Forms are protected against cross-site requests, and pages are sent with a content security policy.
- The server listens on this computer only until you change `ADDR`. Turn on HTTPS before you use it over a network.
- To restore the records, save the backup as `snapshot.json` in an empty data folder and start the application. Files that the application keeps outside its records, where it has any, must be copied separately.

## Project layout

    main.go                 settings and start
    internal/domain/        records, business rules and calculations
    internal/handlers/      pages, forms, CSV exports and JSON API
    internal/platform/      storage, sign-in, audit trail and web server
    ui/templates/           HTML pages
    ui/static/              styles

Build one program file with `go build -trimpath -o bin/ .`

## About Zenvosoft

[Zenvosoft](https://www.zenvosoft.com) provides engineering and technology services for small and medium
businesses, with 20+ years of experience in software, automation and IT projects. We start with the work
your team does today, agree on a measurable result, and hand over code and documentation your team can maintain.

**What we do**

- [AI engineering](https://www.zenvosoft.com/services/ai-solutions)
- [Factory automation](https://www.zenvosoft.com/services/factory-automation)
- [Custom software](https://www.zenvosoft.com/services/custom-software-development)
- [Business automation](https://www.zenvosoft.com/services/business-process-automation)
- [Cloud and DevOps](https://www.zenvosoft.com/services/cloud-devops)
- [Data and analytics](https://www.zenvosoft.com/services/data-engineering-analytics)
- [Managed IT and security](https://www.zenvosoft.com/services/managed-it-cybersecurity)
- [Digital platforms](https://www.zenvosoft.com/services/commerce-digital-platforms)
- [SEO, technical SEO and AEO](https://www.zenvosoft.com/services/seo-technical-seo-aeo)

## Contact

Do you want this application adapted to your site, connected to your machines or ERP, or installed for you?

- Contact page: https://www.zenvosoft.com/contact
- Email: [hello@zenvosoft.com](mailto:hello@zenvosoft.com)
- Website: https://www.zenvosoft.com

## Contributors

Designed, written and maintained by **Zenvosoft**.

Copyright 2026 Zenvosoft.
<!-- /zenvosoft -->
