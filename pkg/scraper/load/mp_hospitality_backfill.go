package load

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/willondrik/hoc-spend/pkg/scraper/types"
)

// MPHospitalityItemBackfillResult describes an additive repair of supplier
// details for one House hospitality source page.
type MPHospitalityItemBackfillResult struct {
	CandidateEvents      int
	MatchedEvents        int
	ItemsInserted        int
	EventsWithoutDetails int
	UnmatchedEvents      int
}

// MPHospitalityItemBackfillPages returns source pages that contain a zero-item
// hospitality event or whose supplier rows do not reconcile to the source
// event total. A non-positive limit returns every page.
func (l *Loader) MPHospitalityItemBackfillPages(ctx context.Context, limit int) ([]string, error) {
	if limit < 0 {
		return nil, fmt.Errorf("MP hospitality item backfill page limit must not be negative")
	}
	query := `
SELECT source_url
FROM (
    SELECT h.source_url
    FROM mp_hospitality_expenses h
    LEFT JOIN mp_hospitality_expense_items i ON i.hospitality_expense_id = h.id
    GROUP BY h.id, h.source_url, h.total_cost
    HAVING count(i.id) = 0 OR coalesce(sum(i.cost), 0) <> h.total_cost
) candidates
GROUP BY source_url
ORDER BY source_url`
	args := []any{}
	if limit > 0 {
		query += " LIMIT $1"
		args = append(args, limit)
	}
	rows, err := l.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list MP hospitality item backfill pages: %w", err)
	}
	defer rows.Close()
	pages := make([]string, 0)
	for rows.Next() {
		var sourceURL string
		if err := rows.Scan(&sourceURL); err != nil {
			return nil, fmt.Errorf("scan MP hospitality item backfill page: %w", err)
		}
		pages = append(pages, sourceURL)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read MP hospitality item backfill pages: %w", err)
	}
	return pages, nil
}

// BackfillMPHospitalityItems repairs supplier rows only for pre-existing
// zero-item or total-mismatched parent events from sourceURL. It never inserts
// or updates a parent event, which preserves historical event records.
func (l *Loader) BackfillMPHospitalityItems(ctx context.Context, sourceURL string, expenses []*types.HospitalityExpense) (MPHospitalityItemBackfillResult, error) {
	result := MPHospitalityItemBackfillResult{}
	sourceURL = strings.TrimSpace(sourceURL)
	if sourceURL == "" {
		return result, fmt.Errorf("MP hospitality item backfill source URL is required")
	}
	tx, err := l.pool.Begin(ctx)
	if err != nil {
		return result, fmt.Errorf("begin MP hospitality item backfill: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // Commit makes this a no-op.

	rows, err := tx.Query(ctx, `
SELECT h.id, h.source_date, h.location, h.attendance, h.purpose, h.event_type,
       h.total_cost, h.cost_per_person, h.is_refunded
FROM mp_hospitality_expenses h
LEFT JOIN mp_hospitality_expense_items i ON i.hospitality_expense_id = h.id
WHERE h.source_url = $1
GROUP BY h.id, h.source_key
HAVING count(i.id) = 0 OR coalesce(sum(i.cost), 0) <> max(h.total_cost)
ORDER BY h.id`, sourceURL)
	if err != nil {
		return result, fmt.Errorf("read MP hospitality item backfill candidates: %w", err)
	}
	byEvent := make(map[string][]int64)
	for rows.Next() {
		var id int64
		var expense types.HospitalityExpense
		if err := rows.Scan(&id, &expense.Date, &expense.Location, &expense.Attendance, &expense.Purpose, &expense.Event.Type, &expense.TotalCost, &expense.CostPerPerson, &expense.IsRefunded); err != nil {
			rows.Close()
			return result, fmt.Errorf("scan MP hospitality item backfill candidate: %w", err)
		}
		key, err := mpHospitalityEventMatchKey(expense)
		if err != nil {
			rows.Close()
			return result, fmt.Errorf("create MP hospitality item backfill candidate key: %w", err)
		}
		byEvent[key] = append(byEvent[key], id)
		result.CandidateEvents++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return result, fmt.Errorf("read MP hospitality item backfill candidates: %w", err)
	}
	rows.Close()

	batch := &pgx.Batch{}
	for _, expense := range expenses {
		if expense == nil {
			return result, fmt.Errorf("MP hospitality item backfill expense is nil")
		}
		eventKey, err := mpHospitalityEventMatchKey(*expense)
		if err != nil {
			return result, fmt.Errorf("create MP hospitality item backfill event key: %w", err)
		}
		ids := byEvent[eventKey]
		if len(ids) == 0 {
			continue
		}
		eventID := ids[0]
		byEvent[eventKey] = ids[1:]
		if len(expense.Event.ExpenseItems) == 0 {
			result.EventsWithoutDetails++
			continue
		}
		result.MatchedEvents++
		if _, err := tx.Exec(ctx, `DELETE FROM mp_hospitality_expense_items WHERE hospitality_expense_id = $1`, eventID); err != nil {
			return result, fmt.Errorf("delete stale MP hospitality item backfill rows: %w", err)
		}
		occurrences := make(map[string]int, len(expense.Event.ExpenseItems))
		for _, item := range expense.Event.ExpenseItems {
			baseItemKey, err := sourceKey("mp-hospitality-item", item)
			if err != nil {
				return result, fmt.Errorf("create MP hospitality item backfill item key: %w", err)
			}
			occurrences[baseItemKey]++
			itemKey, err := occurrenceSourceKey(baseItemKey, occurrences[baseItemKey])
			if err != nil {
				return result, fmt.Errorf("create MP hospitality item backfill item occurrence key: %w", err)
			}
			batch.Queue(`
INSERT INTO mp_hospitality_expense_items (hospitality_expense_id, source_key, claim, supplier, cost)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (hospitality_expense_id, source_key) DO NOTHING`, eventID, itemKey, sourceText(item.Claim), sourceText(item.Supplier), item.Cost)
		}
	}
	for _, ids := range byEvent {
		result.UnmatchedEvents += len(ids)
	}

	if batch.Len() > 0 {
		results := tx.SendBatch(ctx, batch)
		for range batch.Len() {
			tag, err := results.Exec()
			if err != nil {
				_ = results.Close()
				return result, fmt.Errorf("insert MP hospitality item backfill item: %w", err)
			}
			result.ItemsInserted += int(tag.RowsAffected())
		}
		if err := results.Close(); err != nil {
			return result, fmt.Errorf("close MP hospitality item backfill batch: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return result, fmt.Errorf("commit MP hospitality item backfill: %w", err)
	}
	return result, nil
}

// mpHospitalityEventMatchKey is an item-independent semantic fingerprint for
// locating an existing parent during a child-row repair. It intentionally does
// not use the historical parent source key because old rows may have included
// supplier detail that the corrected parser now excludes as malformed.
func mpHospitalityEventMatchKey(expense types.HospitalityExpense) (string, error) {
	return sourceKey("mp-hospitality-event-match", struct {
		Date          string      `json:"date"`
		Location      string      `json:"location"`
		Attendance    int         `json:"attendance"`
		Purpose       string      `json:"purpose"`
		EventType     string      `json:"eventType"`
		TotalCost     types.Money `json:"totalCost"`
		CostPerPerson types.Money `json:"costPerPerson"`
		IsRefunded    bool        `json:"isRefunded"`
	}{
		Date:          sourceText(expense.Date),
		Location:      sourceText(expense.Location),
		Attendance:    expense.Attendance,
		Purpose:       sourceText(expense.Purpose),
		EventType:     sourceText(expense.Event.Type),
		TotalCost:     expense.TotalCost,
		CostPerPerson: expense.CostPerPerson,
		IsRefunded:    expense.IsRefunded,
	})
}
