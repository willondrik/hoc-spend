// Command scraper discovers House of Commons expenditure reports and compares
// them with the configured PostgreSQL database.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/willondrik/hoc-spend/db"
	"github.com/willondrik/hoc-spend/pkg/scraper/extract"
	"github.com/willondrik/hoc-spend/pkg/scraper/load"
	"github.com/willondrik/hoc-spend/pkg/scraper/requests"
	"github.com/willondrik/hoc-spend/pkg/scraper/transform"
	"github.com/willondrik/hoc-spend/pkg/scraper/types"
)

type discovery struct {
	name   string
	domain load.ReportDomain
	fetch  func() (*http.Response, error)
	parse  func(*http.Response) (types.ExpenditureReports, error)
}

type runOptions struct {
	domain                     string
	apply                      bool
	audit                      bool
	enrichMPProfiles           bool
	enrichFormerMPProfiles     bool
	enrichFormerMPID           int64
	mpProfileDiagnostics       string
	mpIdentityMerges           string
	backfillMPHospitalityItems bool
	hospitalitySourceURL       string
	loadMembersOfficeBudget    bool
	resetOfficerReport         bool
	allReports                 bool
	limit                      int
	fiscalYear                 int
	fiscalQuarter              int
}

const (
	mpDetailWorkers            = 12
	houseMemberSearchInterval  = 750 * time.Millisecond
	houseMemberSearchBatchSize = 40
	houseMemberSearchCooldown  = time.Minute
)

func main() {
	var (
		domain                         = flag.String("domain", "all", "report domain to inspect: all, mp, administration, or officer")
		apply                          = flag.Bool("apply", false, "fetch, parse, and load new reports")
		audit                          = flag.Bool("audit", false, "verify parsed and persisted category totals; requires -apply")
		enrichMPProfilesFlag           = flag.Bool("enrich-mp-profiles", false, "rerun current House MP profile enrichment without loading disclosure reports")
		enrichFormerMPProfilesFlag     = flag.Bool("enrich-former-mp-profiles", false, "backfill former MP House profiles for disclosure identities without a public profile URL")
		enrichFormerMPIDFlag           = flag.Int64("enrich-former-mp-id", 0, "backfill one disclosure MP by ID using the historical House search API")
		mpProfileDiagnosticsFlag       = flag.String("mp-profile-diagnostics", "", "write CSV diagnostics for MPs without a House profile URL")
		mpIdentityMergesFlag           = flag.String("consolidate-mp-identities", "", "transactionally consolidate reviewed duplicate MP identities from CSV")
		backfillMPHospitalityItemsFlag = flag.Bool("backfill-mp-hospitality-items", false, "refetch MP hospitality pages and add missing supplier items to existing zero-item events")
		hospitalitySourceURLFlag       = flag.String("hospitality-source-url", "", "with -backfill-mp-hospitality-items, backfill this exact House hospitality page")
		loadMembersOfficeBudgetFlag    = flag.Bool("load-members-office-budget", false, "fetch and insert the current annual Members' Office Budget snapshot if its source-declared fiscal year is new")
		resetOfficerReportFlag         = flag.Bool("reset-officer-report", false, "delete one House Officer period's subjects and detail rows; requires -domain officer and a fiscal period")
		allReports                     = flag.Bool("all", false, "with -apply, process discovered reports including existing reports; ignores -limit")
		limit                          = flag.Int("limit", 1, "maximum new reports to load with -apply; zero loads none")
		fiscalYear                     = flag.Int("fiscal-year", 0, "optional fiscal year filter; requires -fiscal-quarter")
		fiscalQuarter                  = flag.Int("fiscal-quarter", 0, "optional fiscal quarter filter (1-4); requires -fiscal-year")
	)
	flag.Parse()

	opts := runOptions{
		domain:                     *domain,
		apply:                      *apply,
		audit:                      *audit,
		enrichMPProfiles:           *enrichMPProfilesFlag,
		enrichFormerMPProfiles:     *enrichFormerMPProfilesFlag,
		enrichFormerMPID:           *enrichFormerMPIDFlag,
		mpProfileDiagnostics:       *mpProfileDiagnosticsFlag,
		mpIdentityMerges:           *mpIdentityMergesFlag,
		backfillMPHospitalityItems: *backfillMPHospitalityItemsFlag,
		hospitalitySourceURL:       *hospitalitySourceURLFlag,
		loadMembersOfficeBudget:    *loadMembersOfficeBudgetFlag,
		resetOfficerReport:         *resetOfficerReportFlag,
		allReports:                 *allReports,
		limit:                      *limit,
		fiscalYear:                 *fiscalYear,
		fiscalQuarter:              *fiscalQuarter,
	}
	if err := opts.validate(); err != nil {
		log.Fatal(err)
	}

	timeout := 2 * time.Minute
	if opts.apply || opts.enrichMPProfiles || opts.enrichFormerMPProfiles || opts.enrichFormerMPID != 0 || opts.mpProfileDiagnostics != "" || opts.mpIdentityMerges != "" || opts.backfillMPHospitalityItems || opts.loadMembersOfficeBudget || opts.resetOfficerReport {
		timeout = 2 * time.Hour
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	database, err := db.NewContext(ctx)
	if err != nil {
		log.Fatalf("connect database: %v", err)
	}
	defer database.Close()

	loader, err := load.New(database.Pool)
	if err != nil {
		log.Fatalf("create loader: %v", err)
	}
	service := extract.NewSvc(requests.NewRequestManager())
	if opts.enrichMPProfiles {
		if err := enrichMPProfiles(ctx, loader, service); err != nil {
			log.Fatal(err)
		}
		return
	}
	if opts.enrichFormerMPProfiles {
		if err := enrichFormerMPProfiles(ctx, loader, service); err != nil {
			log.Fatal(err)
		}
		return
	}
	if opts.enrichFormerMPID != 0 {
		if err := enrichFormerMPProfileByID(ctx, loader, service, opts.enrichFormerMPID); err != nil {
			log.Fatal(err)
		}
		return
	}
	if opts.mpProfileDiagnostics != "" {
		if err := diagnoseMPProfileMatches(ctx, loader, service, opts.mpProfileDiagnostics); err != nil {
			log.Fatal(err)
		}
		return
	}
	if opts.mpIdentityMerges != "" {
		merges, err := readMPIdentityMerges(opts.mpIdentityMerges)
		if err != nil {
			log.Fatal(err)
		}
		result, err := loader.ConsolidateMPIdentities(ctx, merges)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("MP identity consolidation: merged_mps=%d moved_affiliations=%d merged_affiliations=%d moved_subjects=%d\n", result.MergedMPs, result.MovedAffiliations, result.MergedAffiliations, result.MovedSubjects)
		return
	}
	if opts.backfillMPHospitalityItems {
		if err := backfillMPHospitalityItems(ctx, loader, service, opts); err != nil {
			log.Fatal(err)
		}
		return
	}
	if opts.loadMembersOfficeBudget {
		if err := loadMembersOfficeBudget(ctx, loader, service); err != nil {
			log.Fatal(err)
		}
		return
	}
	if opts.resetOfficerReport {
		deleted, err := loader.ResetOfficerReport(ctx, opts.fiscalYear, opts.fiscalQuarter)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("House Officer reset FY%d Q%d: deleted_subjects=%d\n", opts.fiscalYear, opts.fiscalQuarter, deleted)
		return
	}

	checks := []discovery{
		{name: "MP", domain: load.ReportDomainMP, fetch: service.MpReports, parse: transform.MpExpenditureReports},
		{name: "Administration", domain: load.ReportDomainAdministration, fetch: service.AdminReports, parse: transform.AdministratorExpenditureReports},
		{name: "Officer", domain: load.ReportDomainOfficer, fetch: service.OfficerReports, parse: transform.OfficerExpenditureReports},
	}

	selected, err := selectDiscoveries(*domain, checks)
	if err != nil {
		log.Fatal(err)
	}
	var runErrors []error
	for _, check := range selected {
		if err := runDomain(ctx, database.Pool, loader, service, check, opts); err != nil {
			log.Printf("%v", err)
			runErrors = append(runErrors, err)
		}
	}
	if len(runErrors) > 0 {
		log.Fatal(errors.Join(runErrors...))
	}
	if opts.apply && includesMP(selected) {
		if err := enrichMPProfiles(ctx, loader, service); err != nil {
			log.Fatal(err)
		}
	}
}

func (opts runOptions) validate() error {
	if opts.limit < 0 {
		return fmt.Errorf("-limit must be zero or greater")
	}
	if opts.audit && !opts.apply {
		return fmt.Errorf("-audit requires -apply so persisted data can be verified")
	}
	if opts.enrichMPProfiles && (opts.apply || opts.audit || opts.enrichFormerMPProfiles || opts.enrichFormerMPID != 0 || opts.mpProfileDiagnostics != "" || opts.mpIdentityMerges != "" || opts.backfillMPHospitalityItems || opts.hospitalitySourceURL != "" || opts.loadMembersOfficeBudget || opts.resetOfficerReport || opts.allReports || opts.fiscalYear != 0 || opts.fiscalQuarter != 0 || opts.domain != "all" || opts.limit != 1) {
		return fmt.Errorf("-enrich-mp-profiles cannot be combined with report-loading, audit, domain, limit, or fiscal-period flags")
	}
	if opts.enrichFormerMPProfiles && (opts.apply || opts.audit || opts.enrichFormerMPID != 0 || opts.mpProfileDiagnostics != "" || opts.mpIdentityMerges != "" || opts.backfillMPHospitalityItems || opts.hospitalitySourceURL != "" || opts.loadMembersOfficeBudget || opts.resetOfficerReport || opts.allReports || opts.fiscalYear != 0 || opts.fiscalQuarter != 0 || opts.domain != "all" || opts.limit != 1) {
		return fmt.Errorf("-enrich-former-mp-profiles cannot be combined with report-loading, audit, domain, limit, or fiscal-period flags")
	}
	if opts.enrichFormerMPID < 0 {
		return fmt.Errorf("-enrich-former-mp-id must be greater than zero")
	}
	if opts.enrichFormerMPID != 0 && (opts.apply || opts.audit || opts.mpProfileDiagnostics != "" || opts.mpIdentityMerges != "" || opts.backfillMPHospitalityItems || opts.hospitalitySourceURL != "" || opts.loadMembersOfficeBudget || opts.resetOfficerReport || opts.allReports || opts.fiscalYear != 0 || opts.fiscalQuarter != 0 || opts.domain != "all" || opts.limit != 1) {
		return fmt.Errorf("-enrich-former-mp-id cannot be combined with report-loading, audit, domain, limit, or fiscal-period flags")
	}
	if opts.mpProfileDiagnostics != "" && (opts.apply || opts.audit || opts.mpIdentityMerges != "" || opts.backfillMPHospitalityItems || opts.hospitalitySourceURL != "" || opts.loadMembersOfficeBudget || opts.resetOfficerReport || opts.allReports || opts.fiscalYear != 0 || opts.fiscalQuarter != 0 || opts.domain != "all" || opts.limit != 1) {
		return fmt.Errorf("-mp-profile-diagnostics cannot be combined with report-loading, audit, domain, limit, or fiscal-period flags")
	}
	if opts.mpIdentityMerges != "" && (opts.apply || opts.audit || opts.backfillMPHospitalityItems || opts.hospitalitySourceURL != "" || opts.loadMembersOfficeBudget || opts.resetOfficerReport || opts.allReports || opts.fiscalYear != 0 || opts.fiscalQuarter != 0 || opts.domain != "all" || opts.limit != 1) {
		return fmt.Errorf("-consolidate-mp-identities cannot be combined with report-loading, audit, domain, limit, or fiscal-period flags")
	}
	if (opts.fiscalYear == 0) != (opts.fiscalQuarter == 0) {
		return fmt.Errorf("-fiscal-year and -fiscal-quarter must be supplied together")
	}
	if opts.fiscalYear != 0 && (opts.fiscalYear < 1867 || opts.fiscalQuarter < 1 || opts.fiscalQuarter > 4) {
		return fmt.Errorf("invalid fiscal period FY%d Q%d", opts.fiscalYear, opts.fiscalQuarter)
	}
	if opts.hospitalitySourceURL != "" && !opts.backfillMPHospitalityItems {
		return fmt.Errorf("-hospitality-source-url requires -backfill-mp-hospitality-items")
	}
	if opts.backfillMPHospitalityItems && (opts.apply || opts.audit || opts.enrichMPProfiles || opts.enrichFormerMPProfiles || opts.enrichFormerMPID != 0 || opts.mpProfileDiagnostics != "" || opts.mpIdentityMerges != "" || opts.loadMembersOfficeBudget || opts.resetOfficerReport || opts.fiscalYear != 0 || opts.fiscalQuarter != 0 || opts.domain != "all") {
		return fmt.Errorf("-backfill-mp-hospitality-items cannot be combined with report-loading, audit, enrichment, diagnostics, domain, or fiscal-period flags")
	}
	if opts.loadMembersOfficeBudget && (opts.apply || opts.audit || opts.enrichMPProfiles || opts.enrichFormerMPProfiles || opts.enrichFormerMPID != 0 || opts.mpProfileDiagnostics != "" || opts.mpIdentityMerges != "" || opts.backfillMPHospitalityItems || opts.hospitalitySourceURL != "" || opts.resetOfficerReport || opts.allReports || opts.fiscalYear != 0 || opts.fiscalQuarter != 0 || opts.domain != "all" || opts.limit != 1) {
		return fmt.Errorf("-load-members-office-budget cannot be combined with report-loading, audit, enrichment, diagnostics, backfill, domain, limit, or fiscal-period flags")
	}
	if opts.resetOfficerReport && (opts.apply || opts.audit || opts.enrichMPProfiles || opts.enrichFormerMPProfiles || opts.enrichFormerMPID != 0 || opts.mpProfileDiagnostics != "" || opts.mpIdentityMerges != "" || opts.backfillMPHospitalityItems || opts.hospitalitySourceURL != "" || opts.loadMembersOfficeBudget || opts.allReports || opts.domain != "officer" || opts.fiscalYear == 0 || opts.fiscalQuarter == 0 || opts.limit != 1) {
		return fmt.Errorf("-reset-officer-report requires -domain officer and both fiscal-period flags, and cannot be combined with report-loading or maintenance flags")
	}
	return nil
}

func readMPIdentityMerges(path string) ([]load.MPIdentityMerge, error) {
	path = strings.TrimSpace(path)
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open MP identity merge CSV %q: %w", path, err)
	}
	defer file.Close()
	reader := csv.NewReader(file)
	header, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("read MP identity merge CSV header: %w", err)
	}
	wantHeader := []string{"canonical_mp_id", "duplicate_mp_id", "profile_url", "evidence"}
	if !reflect.DeepEqual(header, wantHeader) {
		return nil, fmt.Errorf("MP identity merge CSV header = %q, want %q", header, wantHeader)
	}
	merges := make([]load.MPIdentityMerge, 0)
	for rowNumber := 2; ; rowNumber++ {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read MP identity merge CSV row %d: %w", rowNumber, err)
		}
		if len(record) != len(wantHeader) {
			return nil, fmt.Errorf("MP identity merge CSV row %d has %d columns, want %d", rowNumber, len(record), len(wantHeader))
		}
		canonicalID, canonicalErr := strconv.ParseInt(strings.TrimSpace(record[0]), 10, 64)
		duplicateID, duplicateErr := strconv.ParseInt(strings.TrimSpace(record[1]), 10, 64)
		if canonicalErr != nil || duplicateErr != nil {
			return nil, fmt.Errorf("MP identity merge CSV row %d has invalid MP IDs", rowNumber)
		}
		merges = append(merges, load.MPIdentityMerge{CanonicalMPID: canonicalID, DuplicateMPID: duplicateID, ExpectedProfileURL: strings.TrimSpace(record[2]), Evidence: strings.TrimSpace(record[3])})
	}
	if len(merges) == 0 {
		return nil, fmt.Errorf("MP identity merge CSV %q has no merge rows", path)
	}
	return merges, nil
}

func includesMP(checks []discovery) bool {
	for _, check := range checks {
		if check.domain == load.ReportDomainMP {
			return true
		}
	}
	return false
}

func selectDiscoveries(value string, checks []discovery) ([]discovery, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "all" {
		return checks, nil
	}
	for _, check := range checks {
		if value == string(check.domain) {
			return []discovery{check}, nil
		}
	}
	return nil, fmt.Errorf("unsupported -domain %q; use all, mp, administration, or officer", value)
}

func runDomain(ctx context.Context, pool *pgxpool.Pool, loader *load.Loader, service *extract.ExtractSvc, check discovery, opts runOptions) error {
	response, err := check.fetch()
	if err != nil {
		return fmt.Errorf("fetch %s report index: %w", check.name, err)
	}
	reports, parseErr := check.parse(response)
	closeErr := response.Body.Close()
	if parseErr != nil {
		return fmt.Errorf("parse %s report index: %w", check.name, parseErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close %s: %w", check.name, closeErr)
	}

	newReports, err := loader.NewReports(ctx, check.domain, reports.Reports)
	if err != nil {
		return fmt.Errorf("compare %s reports with database: %w", check.name, err)
	}

	allReports := filterFiscalPeriod(reports.Reports, opts.fiscalYear, opts.fiscalQuarter)
	newReports = filterFiscalPeriod(newReports, opts.fiscalYear, opts.fiscalQuarter)
	fmt.Printf("%s: discovered=%d new=%d existing=%d", check.name, len(allReports), len(newReports), len(allReports)-len(newReports))
	if opts.fiscalYear != 0 {
		fmt.Printf(" filtered=FY%d Q%d", opts.fiscalYear, opts.fiscalQuarter)
	}
	fmt.Println()
	for _, report := range newReports {
		fmt.Printf("  pending FY%d Q%d %s\n", report.FiscalYear, report.FiscalQuarter, report.URL)
	}
	if !opts.apply {
		return nil
	}

	selected := limitReports(newReports, opts.limit)
	if opts.allReports {
		selected = allReports
	}
	fmt.Printf("%s: applying=%d", check.name, len(selected))
	if opts.allReports {
		fmt.Print(" scope=all-discovered")
	} else {
		fmt.Printf(" limit=%d", opts.limit)
	}
	if opts.audit {
		fmt.Print(" audit=enabled")
	}
	fmt.Println()
	if check.domain == load.ReportDomainMP {
		if err := preflightMPConstituencies(service, selected); err != nil {
			return err
		}
	}
	stats := domainRunStats{}
	for _, report := range selected {
		var result load.DetailLoadResult
		var audit auditResult
		started := time.Now()
		switch check.domain {
		case load.ReportDomainMP:
			fetchStarted := time.Now()
			subjects, profiles, err := mpReportSubjects(service, report)
			if err != nil {
				return fmt.Errorf("build MP FY%d Q%d: %w", report.FiscalYear, report.FiscalQuarter, err)
			}
			fmt.Printf("  built MP FY%d Q%d subjects=%d fetch=%s\n", report.FiscalYear, report.FiscalQuarter, len(subjects), time.Since(fetchStarted).Round(time.Millisecond))
			if err := loader.ReuseExistingMPSubjectProfiles(ctx, report, subjects); err != nil {
				return fmt.Errorf("reuse MP identities FY%d Q%d: %w", report.FiscalYear, report.FiscalQuarter, err)
			}
			profiles = mpProfilesFromSubjects(subjects)
			profileResult, err := loader.InsertNewMPProfiles(ctx, profiles)
			if err != nil {
				return fmt.Errorf("load MP identities FY%d Q%d: %w", report.FiscalYear, report.FiscalQuarter, err)
			}
			loadStarted := time.Now()
			result, err = loader.LoadMPReportWithProgress(ctx, report, subjects, func(completed, total int) {
				if completed%25 == 0 || completed == total {
					fmt.Printf("  persisted MP subjects %d/%d\n", completed, total)
				}
			})
			if err != nil {
				return fmt.Errorf("load MP FY%d Q%d: %w", report.FiscalYear, report.FiscalQuarter, err)
			}
			fmt.Printf("  persisted MP FY%d Q%d load=%s\n", report.FiscalYear, report.FiscalQuarter, time.Since(loadStarted).Round(time.Millisecond))
			if opts.audit {
				auditStarted := time.Now()
				audit = auditMPParsed(report, subjects)
				audit.merge(auditMPPersisted(ctx, pool, report, subjects))
				fmt.Printf("  audited MP FY%d Q%d audit=%s\n", report.FiscalYear, report.FiscalQuarter, time.Since(auditStarted).Round(time.Millisecond))
			}
			fmt.Printf("  MP identities FY%d Q%d received=%d inserted=%d existing=%d duplicates=%d\n", report.FiscalYear, report.FiscalQuarter, profileResult.Received, profileResult.Inserted, profileResult.Existing, profileResult.DuplicateInput)
		case load.ReportDomainAdministration:
			parsed, err := administrationReport(service, report)
			if err != nil {
				return fmt.Errorf("build Administration FY%d Q%d: %w", report.FiscalYear, report.FiscalQuarter, err)
			}
			result, err = loader.LoadAdministrationReport(ctx, parsed)
			if err != nil {
				return fmt.Errorf("load Administration FY%d Q%d: %w", report.FiscalYear, report.FiscalQuarter, err)
			}
			if opts.audit {
				audit = auditAdministrationParsed(parsed)
				audit.merge(auditAdministrationPersisted(ctx, pool, report, parsed))
			}
		case load.ReportDomainOfficer:
			subjects, err := officerReportSubjects(service, report)
			if err != nil {
				return fmt.Errorf("build Officer FY%d Q%d: %w", report.FiscalYear, report.FiscalQuarter, err)
			}
			result, err = loader.LoadOfficerReport(ctx, report, subjects)
			if err != nil {
				return fmt.Errorf("load Officer FY%d Q%d: %w", report.FiscalYear, report.FiscalQuarter, err)
			}
			if opts.audit {
				audit = auditOfficerParsed(report, subjects)
				audit.merge(auditOfficerPersisted(ctx, pool, report, subjects))
			}
		default:
			return fmt.Errorf("apply is not implemented for %s reports", check.name)
		}
		stats.add(result, audit)
		fmt.Printf("  loaded FY%d Q%d reports=%d subjects=%d expenses=%d children=%d existing=%d\n", report.FiscalYear, report.FiscalQuarter, result.Reports, result.Subjects, result.Expenses, result.ChildRecords, result.ExistingRows)
		fmt.Printf("  completed FY%d Q%d total=%s\n", report.FiscalYear, report.FiscalQuarter, time.Since(started).Round(time.Millisecond))
		if opts.audit {
			fmt.Printf("  audit FY%d Q%d %s\n", report.FiscalYear, report.FiscalQuarter, audit)
			for _, detail := range audit.Details {
				fmt.Printf("    audit failure: %s\n", detail)
			}
			for _, detail := range audit.WarningDetails {
				fmt.Printf("    audit warning: %s\n", detail)
			}
		}
	}
	fmt.Printf("%s: processed=%d reports=%d subjects=%d expenses=%d children=%d existing=%d", check.name, stats.Processed, stats.Reports, stats.Subjects, stats.Expenses, stats.ChildRecords, stats.ExistingRows)
	if opts.audit {
		fmt.Printf(" audit-checks=%d audit-failed=%d audit-warnings=%d", stats.Audit.Checked, stats.Audit.Failed, stats.Audit.Warnings)
	}
	fmt.Println()
	if opts.audit && stats.Audit.Failed > 0 {
		return fmt.Errorf("audit failed for %s: %d of %d checks failed", check.name, stats.Audit.Failed, stats.Audit.Checked)
	}
	return nil
}

// mpReportSubjects builds one complete MP report payload. Historic expenditure
// reports do not expose House member profile URLs, and the current House member
// directory is not a complete historical roster. A source-scoped identity from
// the quarterly report URL, period, row name, and constituency prevents unsafe
// cross-period matching to a current or similarly named former member while
// allowing every disclosed subject to be loaded.
func mpReportSubjects(service *extract.ExtractSvc, report types.ExpenditureReport) ([]load.MPReportSubject, []*types.MPDetails, error) {
	summaries, err := mpReportSummaries(service, report)
	if err != nil {
		return nil, nil, err
	}
	type subjectInput struct {
		index    int
		identity string
		province string
		summary  types.MPExpenseSummary
	}
	type subjectResult struct {
		input    subjectInput
		expenses types.MPExpenses
		err      error
	}

	inputs := make([]subjectInput, len(summaries))
	for index, summary := range summaries {
		if summary == nil {
			return nil, nil, fmt.Errorf("report contains a nil MP summary")
		}
		summary.URL = report.URL
		identity, err := mpSourceIdentity(*summary)
		if err != nil {
			return nil, nil, err
		}
		province, found := load.ProvinceForConstituency(summary.Constituency)
		if !found {
			return nil, nil, fmt.Errorf("resolve province for constituency %q: no configured mapping", summary.Constituency)
		}
		inputs[index] = subjectInput{index: index, identity: identity, province: province, summary: *summary}
	}

	jobs := make(chan subjectInput)
	results := make(chan subjectResult, len(inputs))
	workers := min(mpDetailWorkers, len(inputs))
	var workersDone sync.WaitGroup
	workersDone.Add(workers)
	for range workers {
		go func() {
			defer workersDone.Done()
			for input := range jobs {
				expenses, err := mpExpenses(service, input.summary)
				results <- subjectResult{input: input, expenses: expenses, err: err}
			}
		}()
	}
	go func() {
		workersDone.Wait()
		close(results)
	}()
	go func() {
		for _, input := range inputs {
			jobs <- input
		}
		close(jobs)
	}()

	subjects := make([]load.MPReportSubject, len(inputs))
	var firstErr error
	completed := 0
	for result := range results {
		completed++
		if result.err != nil && firstErr == nil {
			firstErr = fmt.Errorf("fetch %s %s details: %w", result.input.summary.Name.FirstName, result.input.summary.Name.LastName, result.err)
		}
		if result.err == nil {
			subjects[result.input.index] = load.MPReportSubject{
				SourceIdentity: result.input.identity,
				Province:       result.input.province,
				Summary:        result.input.summary,
				Expenses:       result.expenses,
			}
		}
		if completed%25 == 0 || completed == len(inputs) {
			fmt.Printf("  fetched MP details %d/%d\n", completed, len(inputs))
		}
	}
	if firstErr != nil {
		return nil, nil, firstErr
	}

	profiles := mpProfilesFromSubjects(subjects)
	return subjects, profiles, nil
}

func mpReportSummaries(service *extract.ExtractSvc, report types.ExpenditureReport) ([]*types.MPExpenseSummary, error) {
	response, err := service.GetByURL(report.URL)
	if err != nil {
		return nil, fmt.Errorf("fetch report page: %w", err)
	}
	doc, parseErr := goquery.NewDocumentFromReader(response.Body)
	closeErr := response.Body.Close()
	if parseErr != nil {
		return nil, fmt.Errorf("parse report page: %w", parseErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close report page: %w", closeErr)
	}

	summaries, err := transform.Mps(doc, report.FiscalYear, report.DateRange, report.FiscalQuarter)
	if err != nil {
		return nil, fmt.Errorf("transform MP summaries: %w", err)
	}
	for _, summary := range summaries {
		if summary == nil {
			return nil, fmt.Errorf("report contains a nil MP summary")
		}
		summary.URL = report.URL
	}
	return summaries, nil
}

func preflightMPConstituencies(service *extract.ExtractSvc, reports []types.ExpenditureReport) error {
	missing := make(map[string]struct{})
	subjectCount := 0
	for _, report := range reports {
		summaries, err := mpReportSummaries(service, report)
		if err != nil {
			return fmt.Errorf("preflight MP FY%d Q%d: %w", report.FiscalYear, report.FiscalQuarter, err)
		}
		subjectCount += len(summaries)
		for _, summary := range summaries {
			if _, found := load.ProvinceForConstituency(summary.Constituency); !found {
				missing[strings.TrimSpace(summary.Constituency)] = struct{}{}
			}
		}
	}
	if len(missing) > 0 {
		constituencies := make([]string, 0, len(missing))
		for constituency := range missing {
			constituencies = append(constituencies, constituency)
		}
		sort.Strings(constituencies)
		return fmt.Errorf("MP constituency preflight found %d unmapped labels: %s", len(constituencies), strings.Join(constituencies, ", "))
	}
	fmt.Printf("  MP constituency preflight reports=%d subjects=%d status=PASS\n", len(reports), subjectCount)
	return nil
}

func loadMembersOfficeBudget(ctx context.Context, loader *load.Loader, service *extract.ExtractSvc) error {
	response, err := service.MembersOfficeBudget()
	if err != nil {
		return fmt.Errorf("fetch members office budget: %w", err)
	}
	doc, parseErr := goquery.NewDocumentFromReader(response.Body)
	closeErr := response.Body.Close()
	if parseErr != nil {
		return fmt.Errorf("parse members office budget page: %w", parseErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close members office budget page: %w", closeErr)
	}
	budget, err := transform.MembersOfficeBudget(doc, "https://www.ourcommons.ca/boie/en/by-laws-and-policies/mas/members-office-budget")
	if err != nil {
		return err
	}
	result, err := loader.LoadMemberOfficeBudget(ctx, budget)
	if err != nil {
		return err
	}
	if result.Existing {
		fmt.Printf("Members' Office Budget FY%d: existing immutable snapshot; no changes\n", result.FiscalYear)
		return nil
	}
	fmt.Printf("Members' Office Budget FY%d: inserted %d constituency budgets effective %s\n", result.FiscalYear, result.Inserted, budget.EffectiveDate)
	return nil
}

func mpExpenses(service *extract.ExtractSvc, summary types.MPExpenseSummary) (types.MPExpenses, error) {
	responses, err := service.AllMpExpenses(types.ExpenseURLs{
		Contract:    strings.TrimSpace(summary.ContractExpenses.URL),
		Hospitality: strings.TrimSpace(summary.HospitalityExpenses.URL),
		Travel:      strings.TrimSpace(summary.TravelExpenses.URL),
	})
	if err != nil {
		return types.MPExpenses{}, fmt.Errorf("fetch category pages: %w", err)
	}
	defer closeResponseBodies(responses)

	contracts, contractCSVURL, err := mpResponseCategory(responses.Contract, transform.MpContractExpenses)
	if err != nil {
		return types.MPExpenses{}, fmt.Errorf("contracts: %w", err)
	}
	hospitality, hospitalityCSVURL, err := mpResponseCategory(responses.Hospitality, transform.MpHospitalityExpenses)
	if err != nil {
		return types.MPExpenses{}, fmt.Errorf("hospitality: %w", err)
	}
	travel, travelCSVURL, err := mpResponseCategory(responses.Travel, transform.MpTravelExpenses)
	if err != nil {
		return types.MPExpenses{}, fmt.Errorf("travel: %w", err)
	}
	return types.MPExpenses{
		Totals:                    types.ExpenseTotals{Salaries: summary.Salaries, Contract: summary.ContractExpenses.TotalAmount, Hospitality: summary.HospitalityExpenses.TotalAmount, Travel: summary.TravelExpenses.TotalAmount},
		ContractExpenses:          contracts,
		ContractExpensesURL:       strings.TrimSpace(summary.ContractExpenses.URL),
		ContractExpensesCSVURL:    contractCSVURL,
		HospitalityExpenses:       hospitality,
		HospitalityExpensesURL:    strings.TrimSpace(summary.HospitalityExpenses.URL),
		HospitalityExpensesCSVURL: hospitalityCSVURL,
		TravelExpenses:            travel,
		TravelExpensesURL:         strings.TrimSpace(summary.TravelExpenses.URL),
		TravelExpensesCSVURL:      travelCSVURL,
	}, nil
}

func mpResponseCategory[T any](response *http.Response, parse func(*goquery.Document) ([]T, error)) ([]T, string, error) {
	if response == nil {
		return []T{}, "", nil
	}
	doc, err := goquery.NewDocumentFromReader(response.Body)
	if err != nil {
		return nil, "", fmt.Errorf("parse page: %w", err)
	}
	entries, err := parse(doc)
	if err != nil {
		return nil, "", fmt.Errorf("transform page: %w", err)
	}
	if entries == nil {
		return []T{}, transform.CSVDownloadURL(doc), nil
	}
	return entries, transform.CSVDownloadURL(doc), nil
}

func mpProfilesFromSubjects(subjects []load.MPReportSubject) []*types.MPDetails {
	profiles := make([]*types.MPDetails, 0, len(subjects))
	seen := make(map[string]struct{}, len(subjects))
	for _, subject := range subjects {
		sourceIdentity := strings.TrimSpace(subject.SourceIdentity)
		if sourceIdentity == "" {
			continue
		}
		if _, exists := seen[sourceIdentity]; exists {
			continue
		}
		profiles = append(profiles, &types.MPDetails{Name: subject.Summary.Name, SourceIdentity: sourceIdentity})
		seen[sourceIdentity] = struct{}{}
	}
	return profiles
}

func enrichMPProfiles(ctx context.Context, loader *load.Loader, service *extract.ExtractSvc) error {
	response, err := service.MpProfileUrl()
	if err != nil {
		return fmt.Errorf("fetch House MP directory: %w", err)
	}
	doc, parseErr := goquery.NewDocumentFromReader(response.Body)
	closeErr := response.Body.Close()
	if parseErr != nil {
		return fmt.Errorf("parse House MP directory: %w", parseErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close House MP directory: %w", closeErr)
	}
	entries, err := transform.MPDirectoryEntries(doc)
	if err != nil {
		return fmt.Errorf("extract House MP directory entries: %w", err)
	}

	updated, former, unmatched, ambiguous, failed := 0, 0, 0, 0, 0
	for index, entry := range entries {
		response, err := service.MpProfileByURL(entry.ProfileURL)
		if err != nil {
			failed++
			fmt.Printf("  MP profile fetch failed name=%q url=%s error=%v\n", strings.TrimSpace(entry.Name.FirstName+" "+entry.Name.LastName), entry.ProfileURL, err)
			continue
		}
		profile, parseErr := transform.GetProfile(response, entry.ProfileURL)
		closeErr := response.Body.Close()
		if parseErr != nil || closeErr != nil {
			failed++
			fmt.Printf("  MP profile parse failed name=%q url=%s error=%v\n", strings.TrimSpace(entry.Name.FirstName+" "+entry.Name.LastName), entry.ProfileURL, errors.Join(parseErr, closeErr))
			continue
		}
		// Use the directory tile name for matching. It is paired with the
		// directory constituency and is less susceptible to profile-page markup
		// variations such as honorifics.
		profile.Name = entry.Name
		result, err := loader.EnrichMPProfile(ctx, profile, entry.Constituency)
		if err != nil {
			failed++
			fmt.Printf("  MP profile load failed name=%q constituency=%q error=%v\n", strings.TrimSpace(entry.Name.FirstName+" "+entry.Name.LastName), entry.Constituency, err)
			continue
		}
		if result.Updated {
			updated++
		}
		if result.FormerMember {
			former++
		}
		switch {
		case result.Unmatched:
			unmatched++
		case result.Ambiguous:
			ambiguous++
		}
		if (index+1)%25 == 0 || index+1 == len(entries) {
			fmt.Printf("  enriched current MP profiles %d/%d updated=%d former=%d unmatched=%d ambiguous=%d failed=%d\n", index+1, len(entries), updated, former, unmatched, ambiguous, failed)
		}
	}
	fmt.Printf("MP profile enrichment: discovered=%d updated=%d former=%d unmatched=%d ambiguous=%d failed=%d\n", len(entries), updated, former, unmatched, ambiguous, failed)
	if failed > 0 {
		return fmt.Errorf("MP profile enrichment completed with %d failed profile requests/parses", failed)
	}
	return nil
}

func enrichFormerMPProfiles(ctx context.Context, loader *load.Loader, service *extract.ExtractSvc) error {
	candidates, err := loader.MPProfilesMissingPublicProfile(ctx)
	if err != nil {
		return fmt.Errorf("find former MP profile backfill candidates: %w", err)
	}

	updated, former, noMatch, ambiguous, failed := 0, 0, 0, 0, 0
	for index, candidate := range candidates {
		if err := waitForHouseMemberSearch(ctx, index); err != nil {
			return err
		}
		results, searchErr := service.SearchMPProfiles(candidate.Name)
		if searchErr != nil {
			failed++
			fmt.Printf("  former MP profile search failed name=%q error=%v\n", displayMPName(candidate.Name), searchErr)
			continue
		}
		entry, matchKind, matchCount := matchHouseMPProfile(candidate, results)
		if matchCount != 1 {
			if matchCount > 1 {
				ambiguous++
			} else {
				noMatch++
			}
			continue
		}

		response, fetchErr := service.MpProfileByURL(entry.ProfileURL)
		if fetchErr != nil {
			failed++
			fmt.Printf("  former MP profile fetch failed name=%q url=%s error=%v\n", displayMPName(candidate.Name), entry.ProfileURL, fetchErr)
			continue
		}
		profile, parseErr := transform.GetProfile(response, entry.ProfileURL)
		closeErr := response.Body.Close()
		if parseErr != nil || closeErr != nil {
			failed++
			fmt.Printf("  former MP profile parse failed name=%q url=%s error=%v\n", displayMPName(candidate.Name), entry.ProfileURL, errors.Join(parseErr, closeErr))
			continue
		}
		if err := loader.EnrichMPProfileByID(ctx, candidate.MPID, profile); err != nil {
			failed++
			fmt.Printf("  former MP profile load failed name=%q url=%s error=%v\n", displayMPName(candidate.Name), entry.ProfileURL, err)
			continue
		}
		updated++
		if profile.IsFormerMember {
			former++
		}
		if (index+1)%25 == 0 || index+1 == len(candidates) {
			fmt.Printf("  enriched missing MP profiles %d/%d updated=%d former=%d no-match=%d ambiguous=%d failed=%d last-match=%s\n", index+1, len(candidates), updated, former, noMatch, ambiguous, failed, matchKind)
		}
	}
	fmt.Printf("Missing MP profile enrichment: candidates=%d updated=%d former=%d no-match=%d ambiguous=%d failed=%d\n", len(candidates), updated, former, noMatch, ambiguous, failed)
	if failed > 0 {
		return fmt.Errorf("former MP profile enrichment completed with %d failed profile requests/parses", failed)
	}
	return nil
}

func enrichFormerMPProfileByID(ctx context.Context, loader *load.Loader, service *extract.ExtractSvc, mpID int64) error {
	candidates, err := loader.MPProfilesMissingPublicProfile(ctx)
	if err != nil {
		return fmt.Errorf("find former MP profile backfill candidate: %w", err)
	}
	for _, candidate := range candidates {
		if candidate.MPID != mpID {
			continue
		}
		results, err := service.SearchMPProfiles(candidate.Name)
		if err != nil {
			return fmt.Errorf("search former MP profile %d: %w", mpID, err)
		}
		entry, _, matches := matchHouseMPProfile(candidate, results)
		if matches != 1 {
			return fmt.Errorf("former MP profile %d has %d eligible historical matches", mpID, matches)
		}
		response, err := service.MpProfileByURL(entry.ProfileURL)
		if err != nil {
			return fmt.Errorf("fetch former MP profile %d: %w", mpID, err)
		}
		profile, parseErr := transform.GetProfile(response, entry.ProfileURL)
		closeErr := response.Body.Close()
		if parseErr != nil || closeErr != nil {
			return fmt.Errorf("parse former MP profile %d: %w", mpID, errors.Join(parseErr, closeErr))
		}
		if err := loader.EnrichMPProfileByID(ctx, candidate.MPID, profile); err != nil {
			return fmt.Errorf("save former MP profile %d: %w", mpID, err)
		}
		fmt.Printf("Former MP profile enrichment: mp_id=%d name=%q url=%s former=%t\n", mpID, displayMPName(candidate.Name), entry.ProfileURL, profile.IsFormerMember)
		return nil
	}
	return fmt.Errorf("former MP profile %d is not missing a public profile URL", mpID)
}

func diagnoseMPProfileMatches(ctx context.Context, loader *load.Loader, service *extract.ExtractSvc, outputPath string) error {
	outputPath = strings.TrimSpace(outputPath)
	if outputPath == "" {
		return fmt.Errorf("MP profile diagnostics output path is required")
	}
	candidates, err := loader.MPProfilesMissingPublicProfile(ctx)
	if err != nil {
		return fmt.Errorf("find MP profile diagnostic candidates: %w", err)
	}
	file, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("create MP profile diagnostics CSV %q: %w", outputPath, err)
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	defer writer.Flush()
	if err := writer.Write([]string{"mp_id", "first_name", "last_name", "constituencies", "classification", "current_matches", "past_matches", "search_results"}); err != nil {
		return fmt.Errorf("write MP profile diagnostics header: %w", err)
	}

	counts := make(map[string]int)
	for index, candidate := range candidates {
		if err := waitForHouseMemberSearch(ctx, index); err != nil {
			return err
		}
		results, searchErr := service.SearchMPProfiles(candidate.Name)
		classification := ""
		currentMatches, pastMatches, serializedResults := []types.MPDirectoryEntry{}, []types.MPDirectoryEntry{}, ""
		if searchErr != nil {
			classification = "search_error: " + searchErr.Error()
		} else {
			currentMatches, pastMatches = matchingMPProfileSearchEntries(candidate, results)
			_, matchKind, matchCount := matchHouseMPProfile(candidate, results)
			classification = classifyMPProfileSearch(candidate, currentMatches, pastMatches, len(results), matchKind, matchCount)
			serializedResults = serializeMPProfileSearchEntries(results)
		}
		counts[classification]++
		if err := writer.Write([]string{
			fmt.Sprintf("%d", candidate.MPID),
			candidate.Name.FirstName,
			candidate.Name.LastName,
			strings.Join(candidate.Constituencies, " | "),
			classification,
			serializeMPDirectoryEntries(currentMatches),
			serializeMPDirectoryEntries(pastMatches),
			serializedResults,
		}); err != nil {
			return fmt.Errorf("write MP profile diagnostics row: %w", err)
		}
		if (index+1)%25 == 0 || index+1 == len(candidates) {
			fmt.Printf("  diagnosed MP profiles %d/%d\n", index+1, len(candidates))
		}
	}
	if err := writer.Error(); err != nil {
		return fmt.Errorf("flush MP profile diagnostics CSV: %w", err)
	}
	fmt.Printf("MP profile diagnostics: candidates=%d output=%s classifications=%v\n", len(candidates), outputPath, counts)
	return nil
}

func classifyMPProfileSearch(candidate types.MPProfileBackfillCandidate, current, past []types.MPDirectoryEntry, resultCount int, matchKind string, matchCount int) string {
	if matchCount == 1 {
		return matchKind
	}
	if matchCount > 1 {
		return "ambiguous_exact_name_match"
	}
	return classifyMPProfileMatches(current, past, resultCount)
}

func waitForHouseMemberSearch(ctx context.Context, completed int) error {
	if completed == 0 {
		return nil
	}
	delay := houseMemberSearchInterval
	if completed%houseMemberSearchBatchSize == 0 {
		delay = houseMemberSearchCooldown
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return nil
	}
}

func matchHistoricalMPProfile(candidate types.MPProfileBackfillCandidate, entries []types.MPDirectoryEntry) (types.MPDirectoryEntry, int) {
	matches := make([]types.MPDirectoryEntry, 0, 1)
	for _, entry := range entries {
		if !sameMPName(candidate.Name, entry.Name) || !containsConstituency(candidate.Constituencies, entry.Constituency) {
			continue
		}
		matches = append(matches, entry)
	}
	if len(matches) != 1 {
		return types.MPDirectoryEntry{}, len(matches)
	}
	return matches[0], 1
}

// matchHouseMPProfile first prefers the original strict name-and-constituency
// match. If redistribution renamed the riding, it can still identify a profile
// only when the House API returns exactly one exact normalized-name result.
func matchHouseMPProfile(candidate types.MPProfileBackfillCandidate, results []types.MPProfileSearchEntry) (types.MPDirectoryEntry, string, int) {
	entries := make([]types.MPDirectoryEntry, 0, len(results))
	for _, result := range results {
		entries = append(entries, result.MPDirectoryEntry)
	}
	if entry, count := matchHistoricalMPProfile(candidate, entries); count != 0 {
		return entry, "name_and_constituency", count
	}
	nameMatches := make([]types.MPDirectoryEntry, 0, 1)
	seenURLs := make(map[string]struct{})
	for _, entry := range entries {
		if !sameMPName(candidate.Name, entry.Name) {
			continue
		}
		if _, exists := seenURLs[entry.ProfileURL]; exists {
			continue
		}
		seenURLs[entry.ProfileURL] = struct{}{}
		nameMatches = append(nameMatches, entry)
	}
	if len(nameMatches) != 1 {
		return types.MPDirectoryEntry{}, "", len(nameMatches)
	}
	return nameMatches[0], "unique_name_riding_change", 1
}

func matchingMPProfileSearchEntries(candidate types.MPProfileBackfillCandidate, results []types.MPProfileSearchEntry) (current, past []types.MPDirectoryEntry) {
	for _, result := range results {
		entry := result.MPDirectoryEntry
		if !sameMPName(candidate.Name, entry.Name) || !containsConstituency(candidate.Constituencies, entry.Constituency) {
			continue
		}
		if result.IsCurrent {
			current = append(current, entry)
		} else {
			past = append(past, entry)
		}
	}
	return current, past
}

func classifyMPProfileMatches(current, past []types.MPDirectoryEntry, resultCount int) string {
	switch {
	case len(past) == 1:
		return "eligible_historical_match"
	case len(past) > 1:
		return "ambiguous_historical_match"
	case len(current) == 1:
		return "current_member_match_only"
	case len(current) > 1:
		return "ambiguous_current_member_match"
	case resultCount == 0:
		return "no_house_search_result"
	default:
		return "no_name_constituency_match"
	}
}

func serializeMPDirectoryEntries(entries []types.MPDirectoryEntry) string {
	parts := make([]string, 0, len(entries))
	for _, entry := range entries {
		parts = append(parts, strings.Join([]string{displayMPName(entry.Name), entry.Constituency, entry.ProfileURL}, " :: "))
	}
	return strings.Join(parts, " || ")
}

func serializeMPProfileSearchEntries(entries []types.MPProfileSearchEntry) string {
	parts := make([]string, 0, len(entries))
	for _, entry := range entries {
		memberType := "past"
		if entry.IsCurrent {
			memberType = "current"
		}
		parts = append(parts, memberType+" :: "+serializeMPDirectoryEntries([]types.MPDirectoryEntry{entry.MPDirectoryEntry}))
	}
	return strings.Join(parts, " || ")
}

func sameMPName(left, right types.PersonName) bool {
	return normalizeMPProfileMatchText(left.FirstName) == normalizeMPProfileMatchText(right.FirstName) &&
		normalizeMPProfileMatchText(left.LastName) == normalizeMPProfileMatchText(right.LastName)
}

func containsConstituency(constituencies []string, want string) bool {
	want = normalizeMPProfileMatchText(want)
	for _, constituency := range constituencies {
		if normalizeMPProfileMatchText(constituency) == want {
			return true
		}
	}
	return false
}

func normalizeMPProfileMatchText(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	for _, prefix := range []string{"the right hon.", "right hon.", "the hon.", "hon.", "the honourable", "honourable", "the honorable", "honorable"} {
		if strings.HasPrefix(value, prefix+" ") {
			value = strings.TrimSpace(strings.TrimPrefix(value, prefix))
			break
		}
	}
	replacer := strings.NewReplacer("—", "-", "–", "-", "’", "'", "`", "'")
	value = replacer.Replace(value)
	return strings.Join(strings.Fields(value), " ")
}

func displayMPName(name types.PersonName) string {
	return strings.TrimSpace(name.FirstName + " " + name.LastName)
}

func mpCategory[T any](service *extract.ExtractSvc, sourceURL string, parse func(*goquery.Document) ([]T, error)) ([]T, error) {
	sourceURL = strings.TrimSpace(sourceURL)
	if sourceURL == "" {
		return []T{}, nil
	}
	response, err := service.GetByURL(sourceURL)
	if err != nil {
		return nil, fmt.Errorf("fetch page: %w", err)
	}
	doc, parseErr := goquery.NewDocumentFromReader(response.Body)
	closeErr := response.Body.Close()
	if parseErr != nil {
		return nil, fmt.Errorf("parse page: %w", parseErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close page: %w", closeErr)
	}
	entries, err := parse(doc)
	if err != nil {
		return nil, fmt.Errorf("transform page: %w", err)
	}
	if entries == nil {
		return []T{}, nil
	}
	return entries, nil
}

func backfillMPHospitalityItems(ctx context.Context, loader *load.Loader, service *extract.ExtractSvc, opts runOptions) error {
	pages := []string{}
	if sourceURL := strings.TrimSpace(opts.hospitalitySourceURL); sourceURL != "" {
		pages = append(pages, sourceURL)
	} else {
		limit := 1
		if opts.allReports {
			limit = 0
		}
		var err error
		pages, err = loader.MPHospitalityItemBackfillPages(ctx, limit)
		if err != nil {
			return err
		}
	}
	if len(pages) == 0 {
		fmt.Println("MP hospitality item backfill: no source pages need item repair")
		return nil
	}

	total := load.MPHospitalityItemBackfillResult{}
	for index, sourceURL := range pages {
		expenses, err := mpCategory(service, sourceURL, transform.MpHospitalityExpenses)
		if err != nil {
			return fmt.Errorf("MP hospitality item backfill page %d/%d %s: %w", index+1, len(pages), sourceURL, err)
		}
		result, err := loader.BackfillMPHospitalityItems(ctx, sourceURL, expenses)
		if err != nil {
			return fmt.Errorf("MP hospitality item backfill page %d/%d %s: %w", index+1, len(pages), sourceURL, err)
		}
		total.CandidateEvents += result.CandidateEvents
		total.MatchedEvents += result.MatchedEvents
		total.ItemsInserted += result.ItemsInserted
		total.EventsWithoutDetails += result.EventsWithoutDetails
		total.UnmatchedEvents += result.UnmatchedEvents
		fmt.Printf("MP hospitality item backfill %d/%d: candidates=%d matched=%d inserted=%d no_source_detail=%d unmatched=%d url=%s\n", index+1, len(pages), result.CandidateEvents, result.MatchedEvents, result.ItemsInserted, result.EventsWithoutDetails, result.UnmatchedEvents, sourceURL)
	}
	fmt.Printf("MP hospitality item backfill complete: pages=%d candidates=%d matched=%d inserted=%d no_source_detail=%d unmatched=%d\n", len(pages), total.CandidateEvents, total.MatchedEvents, total.ItemsInserted, total.EventsWithoutDetails, total.UnmatchedEvents)
	return nil
}

func mpSourceIdentity(summary types.MPExpenseSummary) (string, error) {
	first := normalizeMPIdentityFirstName(summary.Name.FirstName)
	last := strings.ToLower(strings.TrimSpace(summary.Name.LastName))
	riding := strings.ToLower(strings.TrimSpace(summary.Constituency))
	if first == "" && last == "" {
		return "", fmt.Errorf("MP source identity requires a name")
	}
	if riding == "" {
		return "", fmt.Errorf("MP source identity requires a constituency for %s %s", summary.Name.FirstName, summary.Name.LastName)
	}
	// The House summaryId embedded in a quarterly report URL changes when the
	// source republishes the report. Including that URL or fiscal period here
	// would create a second durable MP identity for the same named MP/riding on
	// each re-scrape. The fallback therefore remains stable across periods while
	// retaining constituency to avoid merging same-name MPs from different ridings.
	payload := fmt.Sprintf("%s\x1f%s\x1f%s", first, last, riding)
	digest := sha256.Sum256([]byte(payload))
	return "source://ourcommons.ca/proactivedisclosure/mp/" + hex.EncodeToString(digest[:]), nil
}

func normalizeMPIdentityFirstName(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	for _, prefix := range []string{"the right hon.", "right hon.", "the hon.", "hon.", "the honourable", "honourable", "the honorable", "honorable"} {
		if strings.HasPrefix(value, prefix+" ") {
			return strings.TrimSpace(strings.TrimPrefix(value, prefix))
		}
	}
	return value
}

func officerReportSubjects(service *extract.ExtractSvc, report types.ExpenditureReport) ([]load.OfficerReportSubject, error) {
	response, err := service.AdminReportsByURL(report.URL)
	if err != nil {
		return nil, fmt.Errorf("fetch report page: %w", err)
	}
	doc, parseErr := goquery.NewDocumentFromReader(response.Body)
	closeErr := response.Body.Close()
	if parseErr != nil {
		return nil, fmt.Errorf("parse report page: %w", parseErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close report page: %w", closeErr)
	}

	summaries, err := transform.Officers(doc, report.FiscalYear, report.DateRange, report.FiscalQuarter)
	if err != nil {
		return nil, fmt.Errorf("transform report summaries: %w", err)
	}
	subjects := make([]load.OfficerReportSubject, 0, len(summaries))
	for _, summary := range summaries {
		if summary == nil {
			return nil, fmt.Errorf("report contains a nil officer summary")
		}
		expenses, err := officerExpenses(service, *summary)
		if err != nil {
			return nil, fmt.Errorf("fetch %s %s details: %w", summary.Name.FirstName, summary.Name.LastName, err)
		}
		subjects = append(subjects, load.OfficerReportSubject{Summary: *summary, Expenses: expenses})
	}
	if len(subjects) == 0 {
		return nil, fmt.Errorf("no officer subjects found")
	}
	return subjects, nil
}

func officerExpenses(service *extract.ExtractSvc, summary types.OfficerExpenseSummary) (types.OfficerExpenses, error) {
	contractURL := strings.TrimSpace(summary.ContractExpenses.URL)
	hospitalityURL := strings.TrimSpace(summary.HospitalityExpenses.URL)
	travelURL := strings.TrimSpace(summary.TravelExpenses.URL)

	var contracts []types.OfficerContractExpense
	var contractCSVURL string
	if contractURL != "" {
		entries, csvURL, err := officerCategory(service, contractURL, transform.OfficerContractExpenses)
		if err != nil {
			return types.OfficerExpenses{}, fmt.Errorf("contracts: %w", err)
		}
		contracts = entries
		contractCSVURL = csvURL
	}
	var hospitality []types.OfficerHospitalityExpense
	var hospitalityCSVURL string
	if hospitalityURL != "" {
		entries, csvURL, err := officerCategory(service, hospitalityURL, transform.OfficerHospitalityExpenses)
		if err != nil {
			return types.OfficerExpenses{}, fmt.Errorf("hospitality: %w", err)
		}
		hospitality = entries
		hospitalityCSVURL = csvURL
	}
	var travel []types.OfficerTravelExpense
	var travelCSVURL string
	if travelURL != "" {
		entries, csvURL, err := officerCategory(service, travelURL, transform.OfficerTravelExpenses)
		if err != nil {
			return types.OfficerExpenses{}, fmt.Errorf("travel: %w", err)
		}
		travel = entries
		travelCSVURL = csvURL
	}
	return types.OfficerExpenses{
		ContractExpenses:          contracts,
		ContractExpensesURL:       contractURL,
		ContractExpensesCSVURL:    contractCSVURL,
		HospitalityExpenses:       hospitality,
		HospitalityExpensesURL:    hospitalityURL,
		HospitalityExpensesCSVURL: hospitalityCSVURL,
		TravelExpenses:            travel,
		TravelExpensesURL:         travelURL,
		TravelExpensesCSVURL:      travelCSVURL,
	}, nil
}

func officerCategory[T any](service *extract.ExtractSvc, sourceURL string, parse func(*goquery.Document) ([]T, error)) ([]T, string, error) {
	response, err := service.GetByURL(sourceURL)
	if err != nil {
		return nil, "", fmt.Errorf("fetch page: %w", err)
	}
	doc, parseErr := goquery.NewDocumentFromReader(response.Body)
	closeErr := response.Body.Close()
	if parseErr != nil {
		return nil, "", fmt.Errorf("parse page: %w", parseErr)
	}
	if closeErr != nil {
		return nil, "", fmt.Errorf("close page: %w", closeErr)
	}
	entries, err := parse(doc)
	if err != nil {
		return nil, "", fmt.Errorf("transform page: %w", err)
	}
	return entries, transform.CSVDownloadURL(doc), nil
}

func filterFiscalPeriod(reports []types.ExpenditureReport, fiscalYear, fiscalQuarter int) []types.ExpenditureReport {
	if fiscalYear == 0 {
		return reports
	}
	filtered := make([]types.ExpenditureReport, 0, 1)
	for _, report := range reports {
		if report.FiscalYear == fiscalYear && report.FiscalQuarter == fiscalQuarter {
			filtered = append(filtered, report)
		}
	}
	return filtered
}

func limitReports(reports []types.ExpenditureReport, limit int) []types.ExpenditureReport {
	if limit <= 0 {
		return []types.ExpenditureReport{}
	}
	if len(reports) <= limit {
		return reports
	}
	return reports[:limit]
}

func administrationReport(service *extract.ExtractSvc, report types.ExpenditureReport) (types.AdminReport, error) {
	response, err := service.AdminReportsByURL(report.URL)
	if err != nil {
		return types.AdminReport{}, fmt.Errorf("fetch report page: %w", err)
	}
	urls, parseErr := transform.AdminExpenseUrls(response)
	closeErr := response.Body.Close()
	if parseErr != nil {
		return types.AdminReport{}, fmt.Errorf("parse report category URLs: %w", parseErr)
	}
	if closeErr != nil {
		return types.AdminReport{}, fmt.Errorf("close report page: %w", closeErr)
	}

	responses, err := service.AllMpExpenses(types.ExpenseURLs{Contract: urls.Contract, Hospitality: urls.Hospitality, Travel: urls.Travel})
	if err != nil {
		return types.AdminReport{}, fmt.Errorf("fetch category pages: %w", err)
	}
	defer closeResponseBodies(responses)

	contractDoc, err := goquery.NewDocumentFromReader(responses.Contract.Body)
	if err != nil {
		return types.AdminReport{}, fmt.Errorf("parse contract page: %w", err)
	}
	hospitalityDoc, err := goquery.NewDocumentFromReader(responses.Hospitality.Body)
	if err != nil {
		return types.AdminReport{}, fmt.Errorf("parse hospitality page: %w", err)
	}
	travelDoc, err := goquery.NewDocumentFromReader(responses.Travel.Body)
	if err != nil {
		return types.AdminReport{}, fmt.Errorf("parse travel page: %w", err)
	}

	contracts, err := transform.AdminContractExpenses(contractDoc)
	if err != nil {
		return types.AdminReport{}, fmt.Errorf("transform contracts: %w", err)
	}
	hospitality, err := transform.AdminHospitalityExpenses(hospitalityDoc)
	if err != nil {
		return types.AdminReport{}, fmt.Errorf("transform hospitality: %w", err)
	}
	travel, err := transform.AdminTravelExpenses(travelDoc)
	if err != nil {
		return types.AdminReport{}, fmt.Errorf("transform travel: %w", err)
	}

	return types.AdminReport{
		Report:      report,
		Contract:    types.AdminContractExpenseCollection{URL: urls.Contract, CSVURL: transform.CSVDownloadURL(contractDoc), Entries: contracts},
		Hospitality: types.AdminHospitalityExpenseCollection{URL: urls.Hospitality, CSVURL: transform.CSVDownloadURL(hospitalityDoc), Entries: hospitality},
		Travel:      types.AdminTravelExpenseCollection{URL: urls.Travel, CSVURL: transform.CSVDownloadURL(travelDoc), Entries: travel},
	}, nil
}

func closeResponseBodies(responses *types.RawExpenseResponses) {
	if responses == nil {
		return
	}
	for _, response := range []*http.Response{responses.Contract, responses.Hospitality, responses.Travel} {
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
	}
}

func init() {
	log.SetFlags(0)
	log.SetOutput(os.Stderr)
}
