package main

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/willondrik/hoc-spend/pkg/scraper/load"
	"github.com/willondrik/hoc-spend/pkg/scraper/types"
)

func TestRunOptionsValidate(t *testing.T) {
	tests := []struct {
		name string
		opts runOptions
		want bool
	}{
		{name: "read-only all domains", opts: runOptions{domain: "all", limit: 1}, want: true},
		{name: "administration apply", opts: runOptions{domain: "administration", apply: true, limit: 1}, want: true},
		{name: "officer apply", opts: runOptions{domain: "officer", apply: true, limit: 1}, want: true},
		{name: "MP apply", opts: runOptions{domain: "mp", apply: true, limit: 1}, want: true},
		{name: "all reports audit", opts: runOptions{domain: "all", apply: true, audit: true, allReports: true}, want: true},
		{name: "MP profile enrichment", opts: runOptions{domain: "all", enrichMPProfiles: true, limit: 1}, want: true},
		{name: "former MP profile enrichment", opts: runOptions{domain: "all", enrichFormerMPProfiles: true, limit: 1}, want: true},
		{name: "single former MP profile enrichment", opts: runOptions{domain: "all", enrichFormerMPID: 42, limit: 1}, want: true},
		{name: "MP profile diagnostics", opts: runOptions{domain: "all", mpProfileDiagnostics: "/tmp/diagnostics.csv", limit: 1}, want: true},
		{name: "MP identity consolidation", opts: runOptions{domain: "all", mpIdentityMerges: "/tmp/merges.csv", limit: 1}, want: true},
		{name: "MP hospitality item backfill", opts: runOptions{domain: "all", backfillMPHospitalityItems: true, limit: 1}, want: true},
		{name: "members office budget", opts: runOptions{domain: "all", loadMembersOfficeBudget: true, limit: 1}, want: true},
		{name: "targeted officer reset", opts: runOptions{domain: "officer", resetOfficerReport: true, fiscalYear: 2025, fiscalQuarter: 2, limit: 1}, want: true},
		{name: "targeted MP hospitality item backfill", opts: runOptions{domain: "all", backfillMPHospitalityItems: true, hospitalitySourceURL: "https://www.ourcommons.ca/proactivedisclosure/en/members/hospitality/2027/1/example", limit: 1}, want: true},
		{name: "audit without apply", opts: runOptions{domain: "all", audit: true, limit: 1}},
		{name: "negative limit", opts: runOptions{domain: "administration", limit: -1}},
		{name: "incomplete period", opts: runOptions{domain: "administration", fiscalYear: 2026, limit: 1}},
		{name: "invalid quarter", opts: runOptions{domain: "administration", fiscalYear: 2026, fiscalQuarter: 5, limit: 1}},
		{name: "enrichment with apply", opts: runOptions{domain: "all", apply: true, enrichMPProfiles: true, limit: 1}},
		{name: "former enrichment with current enrichment", opts: runOptions{domain: "all", enrichMPProfiles: true, enrichFormerMPProfiles: true, limit: 1}},
		{name: "diagnostics with former enrichment", opts: runOptions{domain: "all", enrichFormerMPProfiles: true, mpProfileDiagnostics: "/tmp/diagnostics.csv", limit: 1}},
		{name: "negative former MP ID", opts: runOptions{domain: "all", enrichFormerMPID: -1, limit: 1}},
		{name: "hospitality source URL without backfill", opts: runOptions{domain: "all", hospitalitySourceURL: "https://example.test/hospitality", limit: 1}},
		{name: "hospitality backfill with apply", opts: runOptions{domain: "all", apply: true, backfillMPHospitalityItems: true, limit: 1}},
		{name: "members office budget with apply", opts: runOptions{domain: "all", apply: true, loadMembersOfficeBudget: true, limit: 1}},
		{name: "members office budget with fiscal period", opts: runOptions{domain: "all", loadMembersOfficeBudget: true, fiscalYear: 2026, fiscalQuarter: 1, limit: 1}},
		{name: "officer reset without officer domain", opts: runOptions{domain: "all", resetOfficerReport: true, fiscalYear: 2025, fiscalQuarter: 2, limit: 1}},
		{name: "officer reset without period", opts: runOptions{domain: "officer", resetOfficerReport: true, limit: 1}},
		{name: "officer reset with apply", opts: runOptions{domain: "officer", resetOfficerReport: true, apply: true, fiscalYear: 2025, fiscalQuarter: 2, limit: 1}},
		{name: "officer reset with enrichment", opts: runOptions{domain: "officer", resetOfficerReport: true, enrichMPProfiles: true, fiscalYear: 2025, fiscalQuarter: 2, limit: 1}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.opts.validate()
			if test.want && err != nil {
				t.Fatalf("validate() error = %v", err)
			}
			if !test.want && err == nil {
				t.Fatal("validate() error = nil, want error")
			}
		})
	}
}

func TestReadMPIdentityMerges(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "merges-*.csv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("canonical_mp_id,duplicate_mp_id,profile_url,evidence\n53,515,https://www.ourcommons.ca/Members/en/Shafqat-Ali(110339),single exact House result\n"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	merges, err := readMPIdentityMerges(file.Name())
	if err != nil {
		t.Fatalf("readMPIdentityMerges() error = %v", err)
	}
	want := []load.MPIdentityMerge{{CanonicalMPID: 53, DuplicateMPID: 515, ExpectedProfileURL: "https://www.ourcommons.ca/Members/en/Shafqat-Ali(110339)", Evidence: "single exact House result"}}
	if !reflect.DeepEqual(merges, want) {
		t.Fatalf("readMPIdentityMerges() = %#v, want %#v", merges, want)
	}
}

func TestNormalizeMPProfileMatchText(t *testing.T) {
	tests := map[string]string{
		"Hon. Élisabeth":       "élisabeth",
		"Right Hon. Mark":      "mark",
		"The Honourable Anita": "anita",
		"St. John’s—East":      "st. john's-east",
	}
	for input, want := range tests {
		if got := normalizeMPProfileMatchText(input); got != want {
			t.Errorf("normalizeMPProfileMatchText(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestClassifyMPProfileMatches(t *testing.T) {
	entry := types.MPDirectoryEntry{ProfileURL: "https://example.test/member"}
	tests := []struct {
		name        string
		current     []types.MPDirectoryEntry
		past        []types.MPDirectoryEntry
		resultCount int
		want        string
	}{
		{name: "eligible historical", past: []types.MPDirectoryEntry{entry}, resultCount: 1, want: "eligible_historical_match"},
		{name: "ambiguous historical", past: []types.MPDirectoryEntry{entry, entry}, resultCount: 2, want: "ambiguous_historical_match"},
		{name: "current only", current: []types.MPDirectoryEntry{entry}, resultCount: 1, want: "current_member_match_only"},
		{name: "no API result", resultCount: 0, want: "no_house_search_result"},
		{name: "nonmatching API result", resultCount: 1, want: "no_name_constituency_match"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := classifyMPProfileMatches(test.current, test.past, test.resultCount); got != test.want {
				t.Fatalf("classifyMPProfileMatches() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestClassifyMPProfileSearch(t *testing.T) {
	candidate := types.MPProfileBackfillCandidate{}
	if got := classifyMPProfileSearch(candidate, nil, nil, 1, "unique_name_riding_change", 1); got != "unique_name_riding_change" {
		t.Fatalf("classifyMPProfileSearch() = %q, want unique_name_riding_change", got)
	}
	if got := classifyMPProfileSearch(candidate, nil, nil, 2, "", 2); got != "ambiguous_exact_name_match" {
		t.Fatalf("classifyMPProfileSearch() = %q, want ambiguous_exact_name_match", got)
	}
}

func TestMatchHistoricalMPProfile(t *testing.T) {
	candidate := types.MPProfileBackfillCandidate{
		MPID:           42,
		Name:           types.PersonName{FirstName: "Alain", LastName: "Therrien"},
		Constituencies: []string{"La Prairie", "Example—Riding"},
	}
	match := types.MPDirectoryEntry{Name: types.PersonName{FirstName: "Alain", LastName: "Therrien"}, Constituency: "Example-Riding", ProfileURL: "https://example.test/alain"}

	got, matchCount := matchHistoricalMPProfile(candidate, []types.MPDirectoryEntry{
		{Name: types.PersonName{FirstName: "Other", LastName: "Person"}, Constituency: "La Prairie", ProfileURL: "https://example.test/other"},
		match,
	})
	if matchCount != 1 || !reflect.DeepEqual(got, match) {
		t.Fatalf("matchHistoricalMPProfile() = %#v, %d; want %#v, 1", got, matchCount, match)
	}

	if _, matchCount := matchHistoricalMPProfile(candidate, []types.MPDirectoryEntry{match, {Name: candidate.Name, Constituency: "La Prairie", ProfileURL: "https://example.test/duplicate"}}); matchCount != 2 {
		t.Fatalf("multiple historical matches = %d, want 2", matchCount)
	}
}

func TestMatchHouseMPProfileAllowsOneExactNameAfterRidingRename(t *testing.T) {
	candidate := types.MPProfileBackfillCandidate{Name: types.PersonName{FirstName: "Dan", LastName: "Albas"}, Constituencies: []string{"Central Okanagan—Similkameen—Nicola"}}
	entry := types.MPDirectoryEntry{Name: candidate.Name, Constituency: "Okanagan Lake West—South Kelowna", ProfileURL: "https://example.test/dan"}
	got, kind, count := matchHouseMPProfile(candidate, []types.MPProfileSearchEntry{{MPDirectoryEntry: entry, IsCurrent: true}})
	if count != 1 || kind != "unique_name_riding_change" || !reflect.DeepEqual(got, entry) {
		t.Fatalf("matchHouseMPProfile() = %#v, %q, %d; want %#v, %q, 1", got, kind, count, entry, "unique_name_riding_change")
	}

	if _, _, count := matchHouseMPProfile(candidate, []types.MPProfileSearchEntry{{MPDirectoryEntry: entry}, {MPDirectoryEntry: types.MPDirectoryEntry{Name: candidate.Name, Constituency: "Other", ProfileURL: "https://example.test/other"}}}); count != 2 {
		t.Fatalf("ambiguous exact-name matches = %d, want 2", count)
	}
}

func TestIncludesMP(t *testing.T) {
	if !includesMP([]discovery{{domain: load.ReportDomainAdministration}, {domain: load.ReportDomainMP}}) {
		t.Fatal("includesMP() = false, want true when MP discovery is selected")
	}
	if includesMP([]discovery{{domain: load.ReportDomainAdministration}, {domain: load.ReportDomainOfficer}}) {
		t.Fatal("includesMP() = true, want false without MP discovery")
	}
}

func TestMPSourceIdentity(t *testing.T) {
	base := types.MPExpenseSummary{Name: types.PersonName{FirstName: "Jane", LastName: "Doe"}, Constituency: "Example Riding", URL: "https://example.test/report", FiscalYear: 2026, FiscalQuarter: 1}
	got, err := mpSourceIdentity(base)
	if err != nil {
		t.Fatalf("mpSourceIdentity() error = %v", err)
	}
	if !strings.HasPrefix(got, "source://ourcommons.ca/proactivedisclosure/mp/") {
		t.Fatalf("identity = %q, want source identity URL", got)
	}
	changed := base
	changed.Constituency = "Other Riding"
	changedRiding, err := mpSourceIdentity(changed)
	if err != nil {
		t.Fatalf("mpSourceIdentity(changed riding) error = %v", err)
	}
	if got == changedRiding {
		t.Fatal("identities for different ridings must not be merged")
	}
	changedReport := base
	changedReport.URL = "https://example.test/report?summaryId=republished"
	changedReport.FiscalYear = 2025
	changedReport.FiscalQuarter = 4
	changedReportIdentity, err := mpSourceIdentity(changedReport)
	if err != nil {
		t.Fatalf("mpSourceIdentity(changed report) error = %v", err)
	}
	if got != changedReportIdentity {
		t.Fatalf("identity changed from %q to %q when only report metadata changed", got, changedReportIdentity)
	}
	honorific := base
	honorific.Name.FirstName = "Hon. Jane"
	honorificIdentity, err := mpSourceIdentity(honorific)
	if err != nil {
		t.Fatalf("mpSourceIdentity(honorific) error = %v", err)
	}
	if got != honorificIdentity {
		t.Fatalf("identity changed from %q to %q for an honorific-only name change", got, honorificIdentity)
	}
}

func TestFilterFiscalPeriodAndLimitReports(t *testing.T) {
	reports := []types.ExpenditureReport{
		{FiscalYear: 2026, FiscalQuarter: 1, URL: "https://example.test/2026/1"},
		{FiscalYear: 2025, FiscalQuarter: 4, URL: "https://example.test/2025/4"},
		{FiscalYear: 2025, FiscalQuarter: 3, URL: "https://example.test/2025/3"},
	}

	if got := filterFiscalPeriod(reports, 2025, 4); !reflect.DeepEqual(got, reports[1:2]) {
		t.Fatalf("filterFiscalPeriod() = %#v, want %#v", got, reports[1:2])
	}
	if got := filterFiscalPeriod(reports, 0, 0); !reflect.DeepEqual(got, reports) {
		t.Fatalf("unfiltered reports = %#v, want %#v", got, reports)
	}
	if got := limitReports(reports, 1); !reflect.DeepEqual(got, reports[:1]) {
		t.Fatalf("limitReports() = %#v, want newest report %#v", got, reports[:1])
	}
	if got := limitReports(reports, 0); len(got) != 0 {
		t.Fatalf("zero limit returned %#v, want no reports", got)
	}
}

func TestMPProfilesFromSubjectsUsesUniqueProfileURLs(t *testing.T) {
	subjects := []load.MPReportSubject{
		{SourceIdentity: " source-a ", Summary: types.MPExpenseSummary{Name: types.PersonName{FirstName: "Ada", LastName: "Lovelace"}}},
		{SourceIdentity: "source-a", Summary: types.MPExpenseSummary{Name: types.PersonName{FirstName: "Ada", LastName: "Lovelace"}}},
		{SourceIdentity: "source-b", Summary: types.MPExpenseSummary{Name: types.PersonName{FirstName: "Grace", LastName: "Hopper"}}},
	}

	profiles := mpProfilesFromSubjects(subjects)
	if len(profiles) != 2 || profiles[0].SourceIdentity != "source-a" || profiles[1].SourceIdentity != "source-b" {
		t.Fatalf("mpProfilesFromSubjects() = %#v, want unique trimmed source identities", profiles)
	}
}
