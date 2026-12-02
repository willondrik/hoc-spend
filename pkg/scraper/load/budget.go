package load

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/willondrik/hoc-spend/pkg/scraper/types"
)

// MemberOfficeBudgetLoadResult describes an annual budget snapshot load.
type MemberOfficeBudgetLoadResult struct {
	FiscalYear int
	Existing   bool
	Inserted   int
}

// LoadMemberOfficeBudget stores an immutable annual source snapshot. The House
// overwrites its current budget page instead of retaining an archive, so a later
// run must never update data already stored for the declared fiscal year.
func (l *Loader) LoadMemberOfficeBudget(ctx context.Context, budget types.MemberOfficeBudget) (MemberOfficeBudgetLoadResult, error) {
	result := MemberOfficeBudgetLoadResult{FiscalYear: budget.FiscalYear}
	if budget.FiscalYear < 1867 || strings.TrimSpace(budget.SourceURL) == "" {
		return result, fmt.Errorf("load members office budget: fiscal year and source URL are required")
	}
	effectiveDate, err := time.Parse("2006-01-02", strings.TrimSpace(budget.EffectiveDate))
	if err != nil || effectiveDate.Year() != budget.FiscalYear {
		return result, fmt.Errorf("load members office budget: effective date %q must be in fiscal year %d", budget.EffectiveDate, budget.FiscalYear)
	}
	if len(budget.ElectorSupplements) == 0 || len(budget.GeographicSupplements) == 0 || len(budget.Budgets) == 0 {
		return result, fmt.Errorf("load members office budget: elector, geographic, and constituency tables are required")
	}
	budgets, err := canonicalBudgetRows(budget.Budgets)
	if err != nil {
		return result, err
	}

	tx, err := l.pool.Begin(ctx)
	if err != nil {
		return result, fmt.Errorf("load members office budget: begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // Commit makes this a no-op.

	var snapshotID int64
	err = tx.QueryRow(ctx, `
INSERT INTO member_office_budget_snapshots (fiscal_year, effective_date, source_url)
VALUES ($1, $2, $3)
ON CONFLICT (fiscal_year) DO NOTHING
RETURNING id`, budget.FiscalYear, effectiveDate, strings.TrimSpace(budget.SourceURL)).Scan(&snapshotID)
	if err == pgx.ErrNoRows {
		if err := tx.Commit(ctx); err != nil {
			return result, fmt.Errorf("load members office budget: commit existing snapshot: %w", err)
		}
		result.Existing = true
		return result, nil
	}
	if err != nil {
		return result, fmt.Errorf("load members office budget: insert snapshot: %w", err)
	}

	for _, supplement := range budget.ElectorSupplements {
		rangeText := strings.TrimSpace(supplement.Electors)
		if rangeText == "" {
			return result, fmt.Errorf("load members office budget: elector range is required")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO member_office_budget_elector_supplements (snapshot_id, elector_range, supplement) VALUES ($1, $2, $3)`, snapshotID, rangeText, supplement.Supplement); err != nil {
			return result, fmt.Errorf("load members office budget: insert elector supplement: %w", err)
		}
	}
	for _, supplement := range budget.GeographicSupplements {
		rangeText := strings.TrimSpace(supplement.AreaSqKM)
		if rangeText == "" {
			return result, fmt.Errorf("load members office budget: geographic area range is required")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO member_office_budget_geographic_supplements (snapshot_id, area_sq_km_range, supplement) VALUES ($1, $2, $3)`, snapshotID, rangeText, supplement.Supplement); err != nil {
			return result, fmt.Errorf("load members office budget: insert geographic supplement: %w", err)
		}
	}
	for _, budget := range budgets {
		if _, err := tx.Exec(ctx, `
INSERT INTO member_office_budgets (
    snapshot_id, constituency, basic_budget, elector_supplement,
    geographic_supplement, schedule_supplement, total_member_operating_budget,
    misc_expenditures_account, advertising_expenses_account
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			snapshotID, budget.Constituency, budget.BasicBudget, budget.ElectorSupplement,
			budget.GeographicSupplement, budget.ScheduleSupplement, budget.TotalMemberOperatingBudget,
			budget.MiscExpendituresAccount, budget.AdvertisingExpensesAccount); err != nil {
			return result, fmt.Errorf("load members office budget: insert constituency %q: %w", budget.Constituency, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return result, fmt.Errorf("load members office budget: commit: %w", err)
	}
	result.Inserted = len(budgets)
	return result, nil
}

func canonicalBudgetRows(rows []types.ConstituencyBudget) ([]types.ConstituencyBudget, error) {
	canonical := make([]types.ConstituencyBudget, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		name, found := CanonicalConstituency(row.Constituency)
		if !found {
			return nil, fmt.Errorf("load members office budget: unknown constituency %q", row.Constituency)
		}
		if _, duplicate := seen[name]; duplicate {
			return nil, fmt.Errorf("load members office budget: duplicate constituency %q after normalization", name)
		}
		seen[name] = struct{}{}
		row.Constituency = name
		canonical = append(canonical, row)
	}
	sort.Slice(canonical, func(i, j int) bool { return canonical[i].Constituency < canonical[j].Constituency })
	return canonical, nil
}
