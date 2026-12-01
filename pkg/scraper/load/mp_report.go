package load

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/willondrik/hoc-spend/pkg/scraper/types"
)

// MPReportSubject joins a quarterly MP summary/details payload to the durable
// House of Commons profile URL for that MP. The profile must have been loaded
// before report details are persisted.
type MPReportSubject struct {
	SourceIdentity string
	Province       string
	Summary        types.MPExpenseSummary
	Expenses       types.MPExpenses
}

const mpSubjectsPerTransaction = 50

// ReuseExistingMPSubjectProfiles replaces generated source identities with an
// identity already attached to the same report/name/riding. This protects
// repeated historical loads when a House report URL changes while retaining
// source-scoped identities for previously unseen subjects.
func (l *Loader) ReuseExistingMPSubjectProfiles(ctx context.Context, report types.ExpenditureReport, subjects []MPReportSubject) error {
	for index := range subjects {
		subject := &subjects[index]
		var sourceIdentity string
		err := l.pool.QueryRow(ctx, `
SELECT mps.source_identity
FROM report_subjects
JOIN disclosure_reports ON disclosure_reports.id = report_subjects.report_id
JOIN mp_affiliations ON mp_affiliations.id = report_subjects.mp_affiliation_id
JOIN mps ON mps.id = mp_affiliations.mp_id
JOIN people ON people.id = mps.person_id
WHERE disclosure_reports.domain = 'mp'
  AND disclosure_reports.fiscal_year = $1
  AND disclosure_reports.fiscal_quarter = $2
  AND lower(people.first_name) = lower($3)
  AND lower(people.last_name) = lower($4)
  AND mp_affiliations.constituency = $5
ORDER BY report_subjects.id DESC
LIMIT 1`, report.FiscalYear, report.FiscalQuarter,
			strings.TrimSpace(subject.Summary.Name.FirstName), strings.TrimSpace(subject.Summary.Name.LastName), strings.TrimSpace(subject.Summary.Constituency)).Scan(&sourceIdentity)
		if err == pgx.ErrNoRows {
			continue
		}
		if err != nil {
			return fmt.Errorf("reuse MP profile for %q %q: %w", subject.Summary.Name.FirstName, subject.Summary.Name.LastName, err)
		}
		subject.SourceIdentity = sourceIdentity
	}
	return nil
}

// LoadMPReport writes an MP quarterly report and all supplied MP details. It
// refuses name-only MP matching: every subject must supply an existing durable
// source identity.
func (l *Loader) LoadMPReport(ctx context.Context, report types.ExpenditureReport, subjects []MPReportSubject) (DetailLoadResult, error) {
	return l.LoadMPReportWithProgress(ctx, report, subjects, nil)
}

// LoadMPReportWithProgress writes the report header once, then commits bounded
// batches of MP subjects and their detail rows. A historical quarter can contain
// hundreds of subjects and many traveller rows; a single transaction retains
// hundreds of person-identity advisory locks for too long, while one transaction
// per subject creates excessive remote-database commit overhead. Each subject is
// idempotently keyed, so a later retry safely resumes from the last committed
// batch.
//
// progress is called after each successfully committed subject with its
// one-based completed count and the total number of subjects.
func (l *Loader) LoadMPReportWithProgress(ctx context.Context, report types.ExpenditureReport, subjects []MPReportSubject, progress func(completed, total int)) (DetailLoadResult, error) {
	tx, err := beginLoad(ctx, l)
	if err != nil {
		return DetailLoadResult{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // Commit makes this a no-op.

	reportID, existing, err := ensureReport(ctx, tx, ReportDomainMP, report)
	if err != nil {
		return DetailLoadResult{}, fmt.Errorf("load MP report: %w", err)
	}
	counts := loadCounts{Reports: 1}
	if existing {
		counts.ExistingRows++
	}
	if err := tx.Commit(ctx); err != nil {
		return DetailLoadResult{}, fmt.Errorf("commit MP report header: %w", err)
	}

	committedPeople := make(map[string]int64)
	for batchStart := 0; batchStart < len(subjects); batchStart += mpSubjectsPerTransaction {
		batchEnd := min(batchStart+mpSubjectsPerTransaction, len(subjects))
		subjectTx, err := beginLoad(ctx, l)
		if err != nil {
			return DetailLoadResult{}, err
		}
		batchCounts := loadCounts{}
		people := newCachedPersonResolver(committedPeople)
		if err := people.ensureMPTravellerPeople(ctx, subjectTx, subjects[batchStart:batchEnd]); err != nil {
			_ = subjectTx.Rollback(ctx)
			return DetailLoadResult{}, err
		}
		subjectIDs, loadedHeaders, err := loadMPSubjectHeaders(ctx, subjectTx, reportID, subjects[batchStart:batchEnd])
		if err != nil {
			_ = subjectTx.Rollback(ctx)
			return DetailLoadResult{}, err
		}
		batchCounts.add(loadedHeaders)
		loadedExpenses, err := loadMPSubjectExpenses(ctx, subjectTx, subjectIDs, subjects[batchStart:batchEnd], people)
		if err != nil {
			_ = subjectTx.Rollback(ctx)
			return DetailLoadResult{}, err
		}
		batchCounts.add(loadedExpenses)
		if err := subjectTx.Commit(ctx); err != nil {
			return DetailLoadResult{}, fmt.Errorf("commit MP subjects %d-%d/%d: %w", batchStart+1, batchEnd, len(subjects), err)
		}
		for identity, id := range people.ids {
			committedPeople[identity] = id
		}
		counts.add(batchCounts)
		if progress != nil {
			for index := batchStart; index < batchEnd; index++ {
				progress(index+1, len(subjects))
			}
		}
	}
	return detailResult(counts), nil
}

func loadMPSubjectHeaders(ctx context.Context, tx pgx.Tx, reportID int64, subjects []MPReportSubject) ([]int64, loadCounts, error) {
	if len(subjects) == 0 {
		return nil, loadCounts{}, nil
	}

	sourceIdentities := make([]string, len(subjects))
	provinces := make([]string, len(subjects))
	for index, subject := range subjects {
		sourceIdentities[index] = sourceText(subject.SourceIdentity)
		if sourceIdentities[index] == "" {
			return nil, loadCounts{}, fmt.Errorf("MP report subject source identity is required")
		}
		provinces[index] = sourceText(subject.Province)
		if provinces[index] == "" {
			return nil, loadCounts{}, fmt.Errorf("MP report subject province is required for constituency %q", sourceText(subject.Summary.Constituency))
		}
	}

	mpBatch := &pgx.Batch{}
	for _, sourceIdentity := range sourceIdentities {
		mpBatch.Queue(`SELECT id FROM mps WHERE source_identity = $1`, sourceIdentity)
	}
	mpResults := tx.SendBatch(ctx, mpBatch)
	mpIDs := make([]int64, len(subjects))
	for index, sourceIdentity := range sourceIdentities {
		if err := mpResults.QueryRow().Scan(&mpIDs[index]); err != nil {
			_ = mpResults.Close()
			if err == pgx.ErrNoRows {
				return nil, loadCounts{}, fmt.Errorf("MP source identity %q has not been loaded", sourceIdentity)
			}
			return nil, loadCounts{}, fmt.Errorf("query MP source identity %q: %w", sourceIdentity, err)
		}
	}
	if err := mpResults.Close(); err != nil {
		return nil, loadCounts{}, fmt.Errorf("close MP identity batch: %w", err)
	}

	affiliationBatch := &pgx.Batch{}
	for index, subject := range subjects {
		start, end, _, _ := sourceDateRange(subject.Summary.ReportingPeriod)
		affiliationBatch.Queue(`
INSERT INTO mp_affiliations (mp_id, constituency, caucus, province, effective_from, effective_to)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (mp_id, constituency, caucus) DO UPDATE SET
    province = EXCLUDED.province,
    effective_from = CASE
        WHEN mp_affiliations.effective_from IS NULL THEN EXCLUDED.effective_from
        WHEN EXCLUDED.effective_from IS NULL THEN mp_affiliations.effective_from
        ELSE LEAST(mp_affiliations.effective_from, EXCLUDED.effective_from)
    END,
    effective_to = CASE
        WHEN mp_affiliations.effective_to IS NULL THEN EXCLUDED.effective_to
        WHEN EXCLUDED.effective_to IS NULL THEN mp_affiliations.effective_to
        ELSE GREATEST(mp_affiliations.effective_to, EXCLUDED.effective_to)
    END,
    updated_at = CURRENT_TIMESTAMP
RETURNING id, (xmax = 0)`,
			mpIDs[index], sourceText(subject.Summary.Constituency), sourceText(subject.Summary.Caucus), provinces[index], start, end)
	}
	affiliationResults := tx.SendBatch(ctx, affiliationBatch)
	affiliationIDs := make([]int64, len(subjects))
	counts := loadCounts{Subjects: len(subjects)}
	for index := range subjects {
		var inserted bool
		if err := affiliationResults.QueryRow().Scan(&affiliationIDs[index], &inserted); err != nil {
			_ = affiliationResults.Close()
			return nil, loadCounts{}, fmt.Errorf("insert MP affiliation: %w", err)
		}
		if !inserted {
			counts.ExistingRows++
		}
	}
	if err := affiliationResults.Close(); err != nil {
		return nil, loadCounts{}, fmt.Errorf("close MP affiliation batch: %w", err)
	}

	subjectBatch := &pgx.Batch{}
	for index, subject := range subjects {
		subjectBatch.Queue(`
INSERT INTO report_subjects (
    report_id, mp_affiliation_id, subject_kind, caucus, salaries, travel_total,
    hospitality_total, contract_total, source_url, travel_source_url,
    hospitality_source_url, contract_source_url, travel_csv_url,
    hospitality_csv_url, contract_csv_url
)
VALUES ($1, $2, 'mp', $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
ON CONFLICT (report_id, mp_affiliation_id) DO UPDATE SET
    caucus = EXCLUDED.caucus,
    salaries = EXCLUDED.salaries,
    travel_total = EXCLUDED.travel_total,
    hospitality_total = EXCLUDED.hospitality_total,
    contract_total = EXCLUDED.contract_total,
    source_url = EXCLUDED.source_url,
    travel_source_url = EXCLUDED.travel_source_url,
    hospitality_source_url = EXCLUDED.hospitality_source_url,
    contract_source_url = EXCLUDED.contract_source_url,
    travel_csv_url = EXCLUDED.travel_csv_url,
    hospitality_csv_url = EXCLUDED.hospitality_csv_url,
    contract_csv_url = EXCLUDED.contract_csv_url,
    updated_at = CURRENT_TIMESTAMP
RETURNING id, (xmax = 0)`, reportID, affiliationIDs[index],
			sourceText(subject.Summary.Caucus), subject.Summary.Salaries, subject.Summary.TravelExpenses.TotalAmount,
			subject.Summary.HospitalityExpenses.TotalAmount, subject.Summary.ContractExpenses.TotalAmount,
			sourceText(subject.Summary.URL), sourceText(subject.Expenses.TravelExpensesURL),
			sourceText(subject.Expenses.HospitalityExpensesURL), sourceText(subject.Expenses.ContractExpensesURL),
			sourceText(subject.Expenses.TravelExpensesCSVURL), sourceText(subject.Expenses.HospitalityExpensesCSVURL), sourceText(subject.Expenses.ContractExpensesCSVURL))
	}
	subjectResults := tx.SendBatch(ctx, subjectBatch)
	subjectIDs := make([]int64, len(subjects))
	for index := range subjects {
		var inserted bool
		if err := subjectResults.QueryRow().Scan(&subjectIDs[index], &inserted); err != nil {
			_ = subjectResults.Close()
			return nil, loadCounts{}, fmt.Errorf("insert MP report subject: %w", err)
		}
		if !inserted {
			counts.ExistingRows++
		}
	}
	if err := subjectResults.Close(); err != nil {
		return nil, loadCounts{}, fmt.Errorf("close MP report subject batch: %w", err)
	}
	return subjectIDs, counts, nil
}

func loadMPSubjectExpenses(ctx context.Context, tx pgx.Tx, subjectIDs []int64, subjects []MPReportSubject, people *cachedPersonResolver) (loadCounts, error) {
	if len(subjectIDs) != len(subjects) {
		return loadCounts{}, fmt.Errorf("MP subject ID count %d does not match subject count %d", len(subjectIDs), len(subjects))
	}

	counts := loadCounts{}
	loadedContracts, err := loadMPContracts(ctx, tx, subjectIDs, subjects)
	if err != nil {
		return loadCounts{}, err
	}
	counts.add(loadedContracts)
	for index, subject := range subjects {
		hospitalityURL, err := expenseSourceURL(subject.Expenses.HospitalityExpensesURL, "MP hospitality expense")
		if err != nil && len(subject.Expenses.HospitalityExpenses) > 0 {
			return loadCounts{}, err
		}
		loadedHospitality, err := loadMPHospitality(ctx, tx, subjectIDs[index], hospitalityURL, subject.Expenses.HospitalityExpenses)
		if err != nil {
			return loadCounts{}, err
		}
		counts.add(loadedHospitality)

		travelURL, err := expenseSourceURL(subject.Expenses.TravelExpensesURL, "MP travel expense")
		if err != nil && len(subject.Expenses.TravelExpenses) > 0 {
			return loadCounts{}, err
		}
		loadedTravel, err := loadMPTravels(ctx, tx, subjectIDs[index], travelURL, subject.Expenses.TravelExpenses, people)
		if err != nil {
			return loadCounts{}, err
		}
		counts.add(loadedTravel)
	}
	return counts, nil
}

func loadMPContracts(ctx context.Context, tx pgx.Tx, subjectIDs []int64, subjects []MPReportSubject) (loadCounts, error) {
	if len(subjectIDs) != len(subjects) {
		return loadCounts{}, fmt.Errorf("MP subject ID count %d does not match subject count %d", len(subjectIDs), len(subjects))
	}

	batch := &pgx.Batch{}
	counts := loadCounts{}
	for subjectIndex, subject := range subjects {
		sourceURL, err := expenseSourceURL(subject.Expenses.ContractExpensesURL, "MP contract expense")
		if err != nil && len(subject.Expenses.ContractExpenses) > 0 {
			return loadCounts{}, err
		}

		occurrences := make(map[string]int, len(subject.Expenses.ContractExpenses))
		for _, expense := range subject.Expenses.ContractExpenses {
			if expense == nil {
				return loadCounts{}, fmt.Errorf("MP contract expense is nil")
			}
			baseKey, err := sourceKey("mp-contract", *expense)
			if err != nil {
				return loadCounts{}, fmt.Errorf("create MP contract source key: %w", err)
			}
			occurrences[baseKey]++
			key, err := occurrenceSourceKey(baseKey, occurrences[baseKey])
			if err != nil {
				return loadCounts{}, fmt.Errorf("create MP contract occurrence key: %w", err)
			}
			date, rawDate := sourceDate(expense.Date)
			description := sourceText(expense.Description)
			batch.Queue(`
INSERT INTO mp_contract_expenses (report_subject_id, source_key, source_url, supplier, description, category, expense_date, source_date, total, is_refunded)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (report_subject_id, source_key) DO NOTHING`,
				subjectIDs[subjectIndex], key, sourceURL, sourceText(expense.Supplier), description, contractCategory(description), date, rawDate, expense.Total, expense.IsRefunded)
			counts.Expenses++
		}
	}
	if batch.Len() == 0 {
		return loadCounts{}, nil
	}

	results := tx.SendBatch(ctx, batch)
	for range batch.Len() {
		tag, err := results.Exec()
		if err != nil {
			_ = results.Close()
			return loadCounts{}, fmt.Errorf("insert MP contract: %w", err)
		}
		if tag.RowsAffected() == 0 {
			counts.ExistingRows++
		}
	}
	if err := results.Close(); err != nil {
		return loadCounts{}, fmt.Errorf("close MP contract batch: %w", err)
	}
	return counts, nil
}

func loadMPHospitality(ctx context.Context, tx pgx.Tx, subjectID int64, sourceURL string, expenses []*types.HospitalityExpense) (loadCounts, error) {
	type hospitalityEvent struct {
		items []types.ExpenseItem
	}

	if len(expenses) == 0 {
		return loadCounts{}, nil
	}

	events := make([]hospitalityEvent, len(expenses))
	eventBatch := &pgx.Batch{}
	for index, expense := range expenses {
		if expense == nil {
			return loadCounts{}, fmt.Errorf("MP hospitality expense is nil")
		}
		key, legacyKey, err := mpHospitalityEventSourceKeys(*expense)
		if err != nil {
			return loadCounts{}, fmt.Errorf("create MP hospitality source key: %w", err)
		}
		date, rawDate := sourceDate(expense.Date)
		events[index].items = expense.Event.ExpenseItems
		eventBatch.Queue(`
WITH inserted AS (
    INSERT INTO mp_hospitality_expenses (report_subject_id, source_key, source_url, expense_date, source_date, location, attendance, purpose, event_type, total_cost, cost_per_person, is_refunded)
    SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12
    WHERE NOT EXISTS (
        SELECT 1 FROM mp_hospitality_expenses
        WHERE report_subject_id = $1 AND source_key IN ($2, $13)
    )
    ON CONFLICT (report_subject_id, source_key) DO NOTHING
    RETURNING id
)
SELECT id, TRUE FROM inserted
UNION ALL
SELECT id, FALSE FROM mp_hospitality_expenses
WHERE report_subject_id = $1 AND source_key IN ($2, $13)
  AND NOT EXISTS (SELECT 1 FROM inserted)`,
			subjectID, key, sourceURL, date, rawDate, sourceText(expense.Location), expense.Attendance, sourceText(expense.Purpose), sourceText(expense.Event.Type), expense.TotalCost, expense.CostPerPerson, expense.IsRefunded, legacyKey)
	}

	eventResults := tx.SendBatch(ctx, eventBatch)
	eventIDs := make([]int64, len(events))
	counts := loadCounts{Expenses: len(events)}
	for index := range events {
		var inserted bool
		if err := eventResults.QueryRow().Scan(&eventIDs[index], &inserted); err != nil {
			_ = eventResults.Close()
			return loadCounts{}, fmt.Errorf("insert MP hospitality: %w", err)
		}
		if !inserted {
			counts.ExistingRows++
		}
	}
	if err := eventResults.Close(); err != nil {
		return loadCounts{}, fmt.Errorf("close MP hospitality batch: %w", err)
	}

	itemBatch := &pgx.Batch{}
	for eventIndex, event := range events {
		occurrences := make(map[string]int, len(event.items))
		for _, item := range event.items {
			baseItemKey, err := sourceKey("mp-hospitality-item", item)
			if err != nil {
				return loadCounts{}, fmt.Errorf("create MP hospitality item source key: %w", err)
			}
			occurrences[baseItemKey]++
			itemKey, err := occurrenceSourceKey(baseItemKey, occurrences[baseItemKey])
			if err != nil {
				return loadCounts{}, fmt.Errorf("create MP hospitality item occurrence key: %w", err)
			}
			itemBatch.Queue(`
INSERT INTO mp_hospitality_expense_items (hospitality_expense_id, source_key, claim, supplier, cost)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (hospitality_expense_id, source_key) DO NOTHING`, eventIDs[eventIndex], itemKey, sourceText(item.Claim), sourceText(item.Supplier), item.Cost)
		}
	}
	if itemBatch.Len() == 0 {
		return counts, nil
	}
	itemResults := tx.SendBatch(ctx, itemBatch)
	for range itemBatch.Len() {
		tag, err := itemResults.Exec()
		if err != nil {
			_ = itemResults.Close()
			return loadCounts{}, fmt.Errorf("insert MP hospitality item: %w", err)
		}
		counts.ChildRecords += int(tag.RowsAffected())
	}
	if err := itemResults.Close(); err != nil {
		return loadCounts{}, fmt.Errorf("close MP hospitality item batch: %w", err)
	}
	return counts, nil
}

// mpHospitalityEventSourceKey deliberately excludes nested supplier rows. The
// House presents suppliers in an expandable detail table, so parent-event
// identity must stay stable if that table is corrected or expanded later.
func mpHospitalityEventSourceKey(expense types.HospitalityExpense) (string, error) {
	key, _, err := mpHospitalityEventSourceKeys(expense)
	return key, err
}

// mpHospitalityEventSourceKeys returns the item-independent key used for new
// rows, followed by the legacy full-structure key used by older rows. Looking
// up both allows corrected parses to reuse records created before this repair.
func mpHospitalityEventSourceKeys(expense types.HospitalityExpense) (string, string, error) {
	legacyKey, err := sourceKey("mp-hospitality", expense)
	if err != nil {
		return "", "", err
	}
	expense.Event.ExpenseItems = nil
	key, err := sourceKey("mp-hospitality", expense)
	if err != nil {
		return "", "", err
	}
	return key, legacyKey, nil
}

func loadMPTravels(ctx context.Context, tx pgx.Tx, subjectID int64, sourceURL string, expenses []*types.TravelExpense, people *cachedPersonResolver) (loadCounts, error) {
	type resolvedTraveller struct {
		value    types.Traveller
		personID any
	}
	type resolvedTravel struct {
		value      types.TravelExpense
		travellers []resolvedTraveller
	}

	if len(expenses) == 0 {
		return loadCounts{}, nil
	}
	travels := make([]resolvedTravel, len(expenses))
	for index, expense := range expenses {
		if expense == nil {
			return loadCounts{}, fmt.Errorf("MP travel expense is nil")
		}
		travels[index].value = *expense
		travels[index].travellers = make([]resolvedTraveller, len(expense.Travellers))
		for travellerIndex, traveller := range expense.Travellers {
			var personID any
			if sourceText(traveller.Name.FirstName) != "" || sourceText(traveller.Name.LastName) != "" {
				id, err := people.ensure(ctx, tx, traveller.Name)
				if err != nil {
					return loadCounts{}, fmt.Errorf("resolve MP traveller: %w", err)
				}
				personID = id
			}
			travels[index].travellers[travellerIndex] = resolvedTraveller{value: traveller, personID: personID}
		}
	}

	travelBatch := &pgx.Batch{}
	for _, travel := range travels {
		start, end, sourceStart, sourceEnd := sourceDateRange(travel.value.DateRange)
		travelBatch.Queue(`
WITH inserted AS (
    INSERT INTO mp_travel_expenses (report_subject_id, source_url, claim, sequence, period_start, period_end, source_period_start, source_period_end, transportation_cost, accommodation_cost, meals_and_incidentals_cost, total_cost, regular_flight_points, special_flight_points, usa_flight_points, is_duplicate, is_refunded)
    VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
    ON CONFLICT (report_subject_id, sequence) DO NOTHING
    RETURNING id
)
SELECT id, TRUE FROM inserted
UNION ALL
SELECT id, FALSE FROM mp_travel_expenses
WHERE report_subject_id = $1 AND sequence = $4
  AND NOT EXISTS (SELECT 1 FROM inserted)`,
			subjectID, sourceURL, sourceText(travel.value.Claim), travel.value.Sequence,
			start, end, sourceStart, sourceEnd, travel.value.Costs.Transportation, travel.value.Costs.Accommodation, travel.value.Costs.MealsAndIncidentals,
			travel.value.Costs.Total, travel.value.FlightPoints.Regular, travel.value.FlightPoints.Special, travel.value.FlightPoints.USA, travel.value.IsDuplicate, travel.value.IsRefunded)
	}
	travelResults := tx.SendBatch(ctx, travelBatch)
	travelIDs := make([]int64, len(travels))
	counts := loadCounts{Expenses: len(travels)}
	for index := range travels {
		var inserted bool
		if err := travelResults.QueryRow().Scan(&travelIDs[index], &inserted); err != nil {
			_ = travelResults.Close()
			return loadCounts{}, fmt.Errorf("insert MP travel: %w", err)
		}
		if !inserted {
			counts.ExistingRows++
		}
	}
	if err := travelResults.Close(); err != nil {
		return loadCounts{}, fmt.Errorf("close MP travel batch: %w", err)
	}

	travellerBatch := &pgx.Batch{}
	for travelIndex, travel := range travels {
		for _, traveller := range travel.travellers {
			key, err := sourceKey("mp-traveller", traveller.value)
			if err != nil {
				return loadCounts{}, err
			}
			date, rawDate := sourceDate(traveller.value.Date)
			travellerBatch.Queue(`
INSERT INTO mp_travelers (travel_expense_id, source_key, person_id, traveller_type, purpose, travel_date, source_date, departure_city, destination_city, transportation_mode, distance, distance_unit, emissions, emissions_unit, travel_class)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
ON CONFLICT (travel_expense_id, source_key) DO NOTHING`, travelIDs[travelIndex], key, traveller.personID, sourceText(traveller.value.Type), sourceText(traveller.value.Purpose), date, rawDate, sourceText(traveller.value.DepartureCity), sourceText(traveller.value.DestinationCity), sourceText(traveller.value.TransportationMode), traveller.value.TravelData.Distance, sourceText(traveller.value.TravelData.DistanceUnit), traveller.value.TravelData.Emissions, sourceText(traveller.value.TravelData.EmissionsUnit), sourceText(traveller.value.TravelData.Class))
		}
	}
	if travellerBatch.Len() == 0 {
		return counts, nil
	}
	travellerResults := tx.SendBatch(ctx, travellerBatch)
	for range travellerBatch.Len() {
		tag, err := travellerResults.Exec()
		if err != nil {
			_ = travellerResults.Close()
			return loadCounts{}, fmt.Errorf("insert MP traveller: %w", err)
		}
		counts.ChildRecords += int(tag.RowsAffected())
	}
	if err := travellerResults.Close(); err != nil {
		return loadCounts{}, fmt.Errorf("close MP traveller batch: %w", err)
	}
	return counts, nil
}
