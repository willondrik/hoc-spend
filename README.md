# hoc-spend

`hoc-spend` is a Go library for retrieving and parsing publicly disclosed House of Commons of Canada spending data from [ourcommons.ca](https://www.ourcommons.ca/). It is intended for applications that need structured data from the House of Commons proactive-disclosure pages.

The repository provides reusable HTTP, HTML extraction, transformation, normalization, domain-model, and PostgreSQL-loading packages; a runnable scraper CLI; a PostgreSQL bootstrap schema; and a frontend data-contract document. The CLI discovers, parses, loads, and audits House disclosure reports and annual Members' Office Budget snapshots. The repository does **not** provide an HTTP API or a general-purpose JSON/CSV export workflow; consumers can compose the library packages or query the normalized PostgreSQL schema.

## What it covers

The scraper supports the three proactive-disclosure report domains:

- **Members of Parliament (MPs)** — quarterly report discovery, summary data, and detailed contract, hospitality, and travel expenses.
- **House Administration** — quarterly report discovery and detailed contract, hospitality, and travel expenses.
- **House Officers** — quarterly report discovery, summary data, and detailed contract, hospitality, and travel expenses.

It also includes helpers for retrieving and parsing MP profile information and
the annual Members' Office Budget schedule by constituency.

## How it works

At a high level, an integration follows this sequence:

1. Create a `requests.RequestManager`. It uses a 30-second HTTP timeout and retries retryable failures (HTTP 429 and 5xx responses) up to five times.
2. Create an `extract.ExtractSvc` and fetch one of the House of Commons disclosure index pages.
3. Pass the response to the relevant report-discovery transformer:
   - `transform.MpExpenditureReports`
   - `transform.AdministratorExpenditureReports`
   - `transform.OfficerExpenditureReports`
4. Fetch a report page and parse the report summary or the category links using the relevant transformer.
5. Fetch each category page and pass a `*goquery.Document` to the detailed expense parser.
6. Serialize, store, or otherwise consume the returned types from `pkg/scraper/types`.

For MP reports, `ExtractSvc.AllMpExpenses` can retrieve the contract, hospitality, and travel URLs concurrently after they have been discovered.

### Annual Members' Office Budget snapshots

The House publishes the Members' Office Budget on one page that is overwritten
when a new annual schedule takes effect; it does not expose a historical archive.
Run the dedicated command after applying the schema migration:

```bash
go run ./cmd/scraper -load-members-office-budget
```

The parser requires the page's declared effective date, records that year as an
immutable snapshot, and stores each budget against the canonical constituency
spelling used by `mp_affiliations`. If that source-declared year is already in
the database, the command makes no updates. This protects prior snapshots when
the House page is overwritten and makes pre-release runs harmless.

### Data transformation

The parser adapts the House of Commons HTML tables into typed Go structs. It includes logic for:

- Discovering reporting periods, fiscal years, and fiscal quarters.
- Constructing absolute URLs from relative House of Commons links.
- Parsing Canadian currency with exact decimal arithmetic (`shopspring/decimal`).
- Identifying negative/refunded expense entries.
- Calculating hospitality cost per attendee, rounded to cents; it returns zero when attendance is missing or not positive.
- Parsing nested hospitality and travel detail rows, including travellers, destinations, cost components, and flight points.
- Normalizing selected supplier-name variants through the generated map in `pkg/scraper/utils/supplier_names.go`.
- Handling known travel special cases such as cancelled trips and Maple Leaf Lounge entries.

The scraper depends on the markup published by `ourcommons.ca`; markup or disclosure-format changes may require selector and parsing updates.

## Project layout

```text
cmd/scraper/                  Runnable CLI for disclosure loading, auditing, enrichment, and budget snapshots
db/001_initial_schema.sql     psql bootstrap that creates the hoc_spend database and its schema
docs/database-schema.md       PostgreSQL tables, relationships, views, and loading semantics
docs/frontend-data-contract.md Recommended client-facing serialized API shapes
pkg/scraper/extract/          House of Commons HTTP source endpoints and concurrent MP detail retrieval
pkg/scraper/requests/         HTTP client, timeout, retry, and response-status handling
pkg/scraper/transform/        HTML-to-domain-model parsers for MPs, administration, and officers
pkg/scraper/types/            Shared models for reports, summaries, expenses, people, and travel
pkg/scraper/utils/            Date, currency, name, city, supplier, and calculation helpers
```

### Database model

The PostgreSQL bootstrap separates generic named participants from durable MP
records. `people` stores source names and is used for travellers and officers;
`mps` has a one-to-one link to `people` and owns the latest MP-only profile
enrichment (profile URL, avatar, contact details, offices, roles, and the House
profile's explicit former-member status).
`mp_affiliations` records each MP's historical riding, province/territory, and
caucus combination, uniquely keyed by MP, riding, and caucus. MP quarterly
`report_subjects` rows reference an affiliation, so every expense remains
attributable to one MP while also retaining the riding, province/territory, and
caucus in effect for that disclosure. Province/territory is resolved from the
version-controlled [`pkg/scraper/load/constituency_provinces.csv`](./pkg/scraper/load/constituency_provinces.csv)
during loading; it is not inferred from optional current-MP profile enrichment.
The loader rejects an unknown constituency so new data cannot silently lose its
province/territory. Officer subjects and all traveller references continue to
use `people`.

For the complete table, relationship, constraint, derived-view, and ingestion
reference, see [`docs/database-schema.md`](./docs/database-schema.md). The
matching Mermaid entity-relationship diagram is in
[`diff/fulldb/erd.md`](./diff/fulldb/erd.md).

## Requirements

- **Go 1.25.0 or later** — the module declares `go 1.25.0` in [`go.mod`](./go.mod).
- Network access to `https://www.ourcommons.ca` when fetching live disclosure data.
- **PostgreSQL and `psql`** — required only when initializing or using the included database schema.

No Docker runtime, JavaScript runtime, or API credentials are required by the current implementation. A database is optional for using the scraper library, but PostgreSQL is required if you want to initialize the included schema.

## Dependencies

Direct dependencies are managed with Go modules:

| Dependency | Purpose |
| --- | --- |
| [`github.com/PuerkitoBio/goquery`](https://github.com/PuerkitoBio/goquery) | HTML parsing and CSS-selector queries |
| [`github.com/shopspring/decimal`](https://github.com/shopspring/decimal) | Exact decimal representation and arithmetic for money |

Transitive dependencies are recorded in [`go.sum`](./go.sum). Use `go mod download` to install the complete module dependency set.

## Setup

```bash
git clone https://github.com/willondrik/hoc-spend.git
cd hoc-spend
go mod download
```

Verify the environment and compile all packages:

```bash
go version
go build ./...
```

### PostgreSQL database setup

[`db/001_initial_schema.sql`](./db/001_initial_schema.sql) is a single pasteable fresh-install script. Open `psql` as a role that can create databases:

```bash
sudo -u postgres psql -d postgres
```

At the resulting `postgres=#` prompt, paste the complete contents of `db/001_initial_schema.sql`. The file runs:

```sql
CREATE DATABASE hoc_spend;
\c hoc_spend
```

and then creates the normalized reports, people, expense, supplier, traveller, and index records required by the scraper domains. The `\c hoc_spend` line is a `psql` command and must remain on its own line.

Your PostgreSQL role must be able to create databases. The command respects normal libpq settings such as `PGHOST`, `PGPORT`, `PGUSER`, and `PGPASSWORD`.

This is a **fresh-install script** and intentionally fails if `hoc_spend` already exists. Drop `hoc_spend` before pasting it again. For an existing database, apply the numbered SQL migrations in `db/` manually and in order; the repository does not include an automated migration runner.

#### Hosted database connection

The Go database package accepts a complete PostgreSQL connection URL from
`DATABASE_URL` (preferred) or `DB_URL`. This is the intended configuration for
DigitalOcean Managed Databases because the URL keeps the hosted service's TLS
settings and safely encodes credentials. For example, retain the
`sslmode=require` query parameter supplied by DigitalOcean:

```bash
DATABASE_URL='postgresql://user:password@host:25060/defaultdb?sslmode=require'
```

`db.NewContext(ctx)` parses the URL and calls `Ping` before returning a pool;
it fails fast instead of allowing a scraper run to begin with an unreachable
database. Do not commit this connection URL. The repository's `.env` file is
ignored by Git.

### CLI operations

All CLI operations that access PostgreSQL require `DATABASE_URL` (preferred) or
`DB_URL`. Running the command without `-apply` is a read-only report-discovery
check: it prints discovered, new, and existing periods for the selected domain.

#### Routine disclosure updates

The reporting-period key is `YYYY-QN`, where `YYYY` is the **start** of the
House fiscal year, not its ending year. The House fiscal year runs from April 1
through March 31. For example:

- `2025-Q2` is July 1 through September 30, 2025 (the second quarter of
  FY 2025-2026).
- `2025-Q4` is January 1 through March 31, 2026 (the fourth quarter of
  FY 2025-2026).
- `2026-Q1` is April 1 through June 30, 2026 (the first quarter of
  FY 2026-2027).

For the normal recurring import after the House publishes new disclosures, run:

```bash
go run ./cmd/scraper -apply -audit
```

The command discovers the current MP, House Administration, and House Officer
report indexes, compares each `(domain, fiscal_year, fiscal_quarter)` period
with `disclosure_reports`, and loads only periods that are not already stored.
Existing report headers and their detail rows are skipped. A newly encountered
MP is added using its disclosure-backed source identity; an MP-inclusive run
also refreshes matching current-MP profile metadata after report loading.

By default, `-apply` loads at most **one new report per domain** (`-limit 1`).
If the House has released multiple new periods since the previous import, use a
larger bounded batch, for example:

```bash
go run ./cmd/scraper -apply -audit -limit 10
```

Use `-all` only for an intentional historical reprocessing operation, such as
after fixing a parser or correcting an already-loaded source period:

```bash
go run ./cmd/scraper -apply -all -audit
```

`-all` re-fetches every currently discovered report, including periods already
in the database, and ignores `-limit`. It is not the routine update command.

To inspect or load one disclosure domain, use `-domain mp`,
`-domain administration`, or `-domain officer`. To constrain that operation to
one House reporting period, supply both `-fiscal-year` and `-fiscal-quarter`:

```bash
go run ./cmd/scraper -domain mp -apply -audit -fiscal-year 2026 -fiscal-quarter 1
```

`-audit` requires `-apply`. It compares parsed and persisted values after a
load; it is not a standalone database audit command.

#### Repairing House Officer role-overwrite data

House Officer summary rows are person-role assignments: the same person can
legitimately occur more than once in a reporting period under different roles.
Migration `015` changes the stored identity from person-only to person plus
role. Historical officer periods imported before that migration must be reset
before being reloaded, because their detail rows may have accumulated beneath a
single overwritten person-only subject.

For example, to repair `2025-Q2` (July 1 through September 30, 2025), first
apply migration `015`, then run these commands separately:

```bash
go run ./cmd/scraper -reset-officer-report -domain officer -fiscal-year 2025 -fiscal-quarter 2
go run ./cmd/scraper -domain officer -apply -all -audit -fiscal-year 2025 -fiscal-quarter 2
```

The reset deletes only House Officer subjects for the selected period and their
cascading House Officer expense details. It retains the quarterly report header
and does not affect MP or House Administration records.

`pkg/scraper/load` provides an additive loader for source identities already
represented in the schema:

- `Loader.InsertNewMPProfiles(ctx, profiles)` creates disclosure-backed MP
  records using the deterministic internal `mps.source_identity` key. The
  optional `mps.profile_url` is reserved for the canonical public House member
  profile URL. A normal MP-inclusive `-apply` run enriches current MPs after the
  disclosure reports have been committed. The report loader never matches
  historic MPs by name alone.
- `Loader.NewReports(ctx, domain, reports)` is the read-only preflight for a
  discovered report list. It returns only periods not already hosted, so the
  caller can avoid fetching their detail pages. `Loader.InsertNewReports(ctx,
  domain, reports)` uses the same matching rules and inserts only unseen report
  rows.

Both methods deduplicate the supplied slice before querying, write in a
transactional pgx batch, and use `ON CONFLICT DO NOTHING` as a final guard for
overlapping scraper jobs. They never issue updates, so routine loads add newly
published records rather than rewriting already-hosted data. A caller should
run report discovery, call `NewReports`, and fetch detail pages only for the
returned periods.

#### Complete report-detail loaders

The loader also has one-transaction APIs for complete parsed quarterly reports:

- `Loader.LoadAdministrationReport(ctx, types.AdminReport)`
- `Loader.LoadOfficerReport(ctx, report, []load.OfficerReportSubject)`
- `Loader.LoadMPReport(ctx, report, []load.MPReportSubject)`

Each persists its report header, subjects where applicable, expenses, and
supplier/place/traveller children idempotently. Detail rows are additive and
never update an existing source row. MP subjects are committed in bounded
50-subject transactions, avoiding both quarter-wide identity-lock retention and
the remote-database overhead of one commit per subject; a failed MP run can
safely resume from the last committed batch. Administration and Officer reports
remain single-transaction loads.
MP and Officer report-subject rows are refreshed on every complete report load
so corrected source summary totals and category URLs can be backfilled by a
re-scrape.

For MP report subjects, `MPReportSubject.SourceIdentity` is required and must
already exist in `mps.source_identity`; name-only MP matching is intentionally
not supported. Load MP identities first with `InsertNewMPProfiles`.

After every successful MP-inclusive `-apply` run, the scraper enriches currently
serving MPs with their canonical House profile URL, avatar, contact information,
offices, province, and roles. To rerun only that enrichment pass, run:

```bash
go run ./cmd/scraper -enrich-mp-profiles
```

The enrichment command matches only a unique normalized **name + current
constituency** against an existing disclosure MP. It leaves former MPs and
ambiguous matches untouched, and preserves the synthetic disclosure identity in
`mps.source_identity`.

To backfill former MPs whose disclosure-backed row still lacks a House profile
URL, run the separate historical-profile pass:

```bash
go run ./cmd/scraper -enrich-former-mp-profiles
```

It queries the House search-box API for each unprofiled disclosure identity,
considers only returned historical members, and persists a profile only when
exactly one result has the same normalized name and one of that identity's
historical constituencies. The selected profile updates the canonical URL,
avatar, contact/profile fields, roles, and `is_former_member`; unmatched or
ambiguous API results are left unchanged.

The historical House API is rate-limited, so this pass is deliberately paced in
small batches. To inspect unresolved identities without changing the database,
write a CSV diagnostic report:

```bash
go run ./cmd/scraper -mp-profile-diagnostics /tmp/mp-profile-diagnostics.csv
```

For a single already-audited unresolved MP, use the database ID shown in that
CSV rather than restarting a full historical pass:

```bash
go run ./cmd/scraper -enrich-former-mp-id 123
```

Most source detail rows receive a deterministic SHA-256 `source_key`, scoped
to their parent report or subject. This protects against duplicate writes if a
report is retried after an interruption. Administration hospitality retains its
House-provided `event_id`; Administration travel also retains that published
reference value but uses an occurrence-aware `source_key` because the House can
reuse an event ID within one quarterly report. MP travel uses the parsed source
sequence.

If the database was created using an older version of the bootstrap schema,
apply [`db/002_add_idempotent_load_keys.sql`](./db/002_add_idempotent_load_keys.sql)
and then [`db/003_add_administration_and_officer_report_links.sql`](./db/003_add_administration_and_officer_report_links.sql)
and then [`db/004_add_report_subject_reconciliation.sql`](./db/004_add_report_subject_reconciliation.sql)
and then [`db/005_normalize_traveller_identities.sql`](./db/005_normalize_traveller_identities.sql)
and then [`db/006_add_administration_travel_source_keys.sql`](./db/006_add_administration_travel_source_keys.sql)
and then [`db/007_add_contract_expense_categories.sql`](./db/007_add_contract_expense_categories.sql)
and then [`db/008_add_expense_source_urls.sql`](./db/008_add_expense_source_urls.sql)
and then [`db/009_add_csv_download_urls.sql`](./db/009_add_csv_download_urls.sql)
and then [`db/010_add_mp_source_identities.sql`](./db/010_add_mp_source_identities.sql)
and then [`db/011_add_mp_affiliation_provinces.sql`](./db/011_add_mp_affiliation_provinces.sql)
and then [`db/012_add_advertising_contract_category.sql`](./db/012_add_advertising_contract_category.sql)
and then [`db/013_add_mp_former_member_status.sql`](./db/013_add_mp_former_member_status.sql)
and then [`db/014_add_member_office_budgets.sql`](./db/014_add_member_office_budgets.sql)
and then [`db/015_fix_officer_subject_role_identity.sql`](./db/015_fix_officer_subject_role_identity.sql)
and then [`db/016_normalize_officer_person_honorifics.sql`](./db/016_normalize_officer_person_honorifics.sql)
and then [`db/017_normalize_reviewed_supplier_names.sql`](./db/017_normalize_reviewed_supplier_names.sql)
once before invoking the detail loaders. Migration `014` adds the annual
Members' Office Budget snapshot tables, migration `015` corrects House Officer
subject identity to person plus role, and migration `016` removes House display
honorifics from existing Officer person names so they use the same canonical
formatting as MPs. Migration `017` backfills reviewed supplier spelling,
punctuation, accent, and bilingual-label aliases; the parser applies the same
rules to all incoming supplier fields. Migration `004` adds the
`report_subject_expense_reconciliation` view; it compares MP/Officer source
summary totals with their individually disclosed detail-row totals. Migration
`003` adds nullable category detail URLs without backfilling data:
Administration URLs belong to each report, while Officer URLs belong to each
report subject. A new local database initialized with
`db/001_initial_schema.sql` already has these columns, constraints, and view.

`db/005_normalize_traveller_identities.sql` also repairs confirmed historical
traveller identity splits, removes generic `Designated Traveller` pseudo-people,
and adds `person_expense_totals`. The lookup view exposes MP/officer subject
totals and traveller totals in separate columns, avoiding misleading
double-counting when a person's own travel appears in their subject disclosure.
`db/006_add_administration_travel_source_keys.sql` preserves separate rows when
the House reuses an Administration travel event ID within a reporting period.
`db/007_add_contract_expense_categories.sql` retains each source contract
description and adds a broad normalized category for filtering and aggregation:
`information_technology`, `communications`, `professional_services`,
`office_and_equipment`, `facilities`, `printing_and_translation`,
`training_and_events`, `travel`, or `other`.
`db/012_add_advertising_contract_category.sql` adds the narrower
`advertising` category only where the source description explicitly identifies
advertising or publicity. It is an auditable proxy for advertising-account
analysis, not an official House advertising-account total; broader
`communications` and generic promotional-item descriptions are excluded.

#### Maintenance operations

The following commands are intentionally separate from routine quarterly loads:

| Command | Purpose |
| --- | --- |
| `go run ./cmd/scraper -load-members-office-budget` | Fetch and insert the current annual budget snapshot only when its source-declared effective year is not already stored. |
| `go run ./cmd/scraper -enrich-mp-profiles` | Re-run current-MP profile enrichment without loading reports. |
| `go run ./cmd/scraper -enrich-former-mp-profiles` | Conservatively backfill missing former-MP profiles using the House search API. |
| `go run ./cmd/scraper -enrich-former-mp-id 123` | Attempt a historical-profile backfill for one reviewed MP database ID. |
| `go run ./cmd/scraper -mp-profile-diagnostics /tmp/mp-profile-diagnostics.csv` | Write a diagnostic CSV for MP identities with no public House profile URL. |
| `go run ./cmd/scraper -consolidate-mp-identities reviewed-merges.csv` | Consolidate reviewed duplicate MP identities from a CSV with the exact header `canonical_mp_id,duplicate_mp_id,profile_url,evidence`. |
| `go run ./cmd/scraper -backfill-mp-hospitality-items` | Re-fetch MP hospitality pages and add missing supplier items to existing zero-item events. Add `-hospitality-source-url URL` to limit it to one exact source page. |
| `go run ./cmd/scraper -reset-officer-report -domain officer -fiscal-year YYYY -fiscal-quarter N` | Delete one House Officer period's subjects and cascading detail rows before a role-aware reimport. Run the targeted `-apply -all -audit` command afterward. |

Each maintenance mode is mutually exclusive with report-loading and report-selection
flags. The former-profile bulk pass is paced to respect the House search API.

The expected client/API payloads are documented in [`docs/frontend-data-contract.md`](./docs/frontend-data-contract.md).

### Full historical reprocessing and reconciliation audit

To intentionally re-fetch every currently discovered report in all three
domains, load it idempotently, and print terminal reconciliation statistics,
run:

```bash
go run ./cmd/scraper -apply -all -audit
```

The command prints discovered/new/existing and processed row counts for MPs,
House Administration, and House Officers. For MP and Officer reports it checks
each source summary category total against the parsed detail-item aggregate and
then checks the persisted summary totals against the database aggregates. The
House independently publishes summaries and detail pages; when they disagree,
the command reports an audit warning but does not fail the scrape. Database
query/persistence failures remain audit failures.
Administration currently has no parsed source summary totals, so its audit
verifies parsed category-row counts against persisted category-row counts.
The command finishes all reports in a domain before returning a non-zero status
when an audit check fails.

For a persistent, queryable mismatch report after applying the migration, run:

```sql
SELECT *
FROM report_subject_expense_reconciliation
WHERE contract_mismatch OR hospitality_mismatch OR travel_mismatch
ORDER BY fiscal_year DESC, fiscal_quarter DESC, subject_kind, last_name, first_name;
```

For a suspect travel total, `travel_summary_total` is the authoritative value
shown on the House quarterly report, `travel_detail_total` is the scraper's
aggregate of individual travel rows, and `travel_delta` is detail minus summary.
Re-scrape the affected fiscal period with `-apply -all -audit` after deploying
this change to refresh the stored source totals; use mismatched subjects as
fixtures when extending the travel parser.

### Data and frontend contract

The PostgreSQL schema is normalized for ingestion and querying; it is not intended to be returned directly to a browser. An API layer should map database `snake_case` fields into the serialized `camelCase` contracts in [`docs/frontend-data-contract.md`](./docs/frontend-data-contract.md).

The contract documents report discovery, MP, House Administration, House Officer, and optional MP-profile shapes. It also records source-data limitations such as missing dates, missing attendance, refunds, and duplicate travel rows.

## Using the library

The packages are designed to be composed by a host application. The following example discovers available MP expenditure reports:

```go
package main

import (
	"fmt"
	"log"

	"github.com/willondrik/hoc-spend/pkg/scraper/extract"
	"github.com/willondrik/hoc-spend/pkg/scraper/requests"
	"github.com/willondrik/hoc-spend/pkg/scraper/transform"
)

func main() {
	requestManager := requests.NewRequestManager()
	service := extract.NewSvc(requestManager)

	response, err := service.MpReports()
	if err != nil {
		log.Fatal(err)
	}
	defer response.Body.Close()

	reports, err := transform.MpExpenditureReports(response)
	if err != nil {
		log.Fatal(err)
	}

	for _, report := range reports.Reports {
		fmt.Printf("FY %d Q%d: %s\n", report.FiscalYear, report.FiscalQuarter, report.URL)
	}
}
```

### Response-body ownership

`RequestManager.Get` returns an `*http.Response`. The caller owns the response body and must call `Close` after parsing it. This also applies to responses returned from `ExtractSvc` methods, including the three responses inside `types.RawExpenseResponses`.

### Output models

Models in `pkg/scraper/types` include JSON tags for most public data structures, so callers can marshal them with Go's standard `encoding/json` package. Monetary values are represented by `types.Money` (an alias of `decimal.Decimal`) and are configured to marshal as JSON numbers rather than quoted strings.

## Configuration

The scraper parsers have no required environment variables. PostgreSQL settings
are required only when using the optional database package or loader.

| Variable | Effect |
| --- | --- |
| `PC_SCRAPER_DEBUG_HOSP` | Enables verbose diagnostic output while parsing MP hospitality tables when set to any non-empty value other than `0`. |
| `PGHOST`, `PGPORT`, `PGUSER`, `PGPASSWORD` | Standard PostgreSQL/libpq connection settings used by `psql` when running `db/001_initial_schema.sql`. |
| `DATABASE_URL` | Preferred complete PostgreSQL URL used by `db.New` / `db.NewContext`; retain DigitalOcean TLS options such as `sslmode=require`. |
| `DB_URL` | Fallback complete PostgreSQL URL when `DATABASE_URL` is unset. |

For example:

```bash
PC_SCRAPER_DEBUG_HOSP=1 go test ./pkg/scraper/transform
```

## Testing and development

Run all tests:

```bash
go test ./...
```

Run a specific package's tests:

```bash
go test ./pkg/scraper/transform
go test ./pkg/scraper/utils
```

Format Go source before committing changes:

```bash
gofmt -w cmd pkg
```

## Current limitations

- There is no implemented HTTP API; `docs/frontend-data-contract.md` defines the recommended serialized contract for one.
- The CLI is PostgreSQL-backed and writes normalized source data; it does not provide a general JSON/CSV export or browser-facing query API.
- House Administration summary parsing (`transform.Admins`) is currently a stub; its detailed expense parsers are implemented.
- HTML selectors target the current House of Commons disclosure pages and need maintenance if their HTML structure changes.
- Some parsing helpers contain diagnostic output or edge-case handling intended for ongoing scraper development.

## Contributing

When adding or changing a parser:

1. Preserve the existing domain types and exact-decimal handling for monetary values.
2. Add fixture-based tests for new or changed table layouts and edge cases.
3. Run `gofmt -w` on changed Go files.
4. Run `go test ./...` before opening a change.
5. When changing persistence or API-facing data, update `db/001_initial_schema.sql`, `docs/frontend-data-contract.md`, and this README together.
6. Document any new environment variables, persistence integrations, or runnable commands here.