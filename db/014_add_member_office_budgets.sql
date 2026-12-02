-- Stores append-only annual snapshots from the House Members' Office Budget
-- page. The source page is overwritten annually and does not provide history,
-- so fiscal_year is unique and routine scraper runs never update it.

BEGIN;

CREATE TABLE IF NOT EXISTS member_office_budget_snapshots (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    fiscal_year INTEGER NOT NULL UNIQUE CHECK (fiscal_year BETWEEN 1867 AND 9999),
    effective_date DATE NOT NULL,
    source_url TEXT NOT NULL,
    scraped_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS member_office_budget_elector_supplements (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    snapshot_id BIGINT NOT NULL REFERENCES member_office_budget_snapshots(id) ON DELETE CASCADE,
    elector_range TEXT NOT NULL,
    supplement NUMERIC(14, 2) NOT NULL,
    CONSTRAINT member_office_budget_elector_supplements_key UNIQUE (snapshot_id, elector_range)
);

CREATE TABLE IF NOT EXISTS member_office_budget_geographic_supplements (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    snapshot_id BIGINT NOT NULL REFERENCES member_office_budget_snapshots(id) ON DELETE CASCADE,
    area_sq_km_range TEXT NOT NULL,
    supplement NUMERIC(14, 2) NOT NULL,
    CONSTRAINT member_office_budget_geographic_supplements_key UNIQUE (snapshot_id, area_sq_km_range)
);

CREATE TABLE IF NOT EXISTS member_office_budgets (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    snapshot_id BIGINT NOT NULL REFERENCES member_office_budget_snapshots(id) ON DELETE CASCADE,
    constituency TEXT NOT NULL,
    basic_budget NUMERIC(14, 2) NOT NULL,
    elector_supplement NUMERIC(14, 2) NOT NULL,
    geographic_supplement NUMERIC(14, 2) NOT NULL,
    schedule_supplement NUMERIC(14, 2) NOT NULL,
    total_member_operating_budget NUMERIC(14, 2) NOT NULL,
    misc_expenditures_account NUMERIC(14, 2) NOT NULL,
    advertising_expenses_account NUMERIC(14, 2) NOT NULL,
    CONSTRAINT member_office_budgets_snapshot_constituency_key UNIQUE (snapshot_id, constituency)
);

CREATE INDEX IF NOT EXISTS member_office_budgets_constituency_idx
    ON member_office_budgets (constituency);

COMMIT;