package transform

import (
	"reflect"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/willondrik/hoc-spend/pkg/scraper/types"
)

func TestMembersOfficeBudget(t *testing.T) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(`
<p>The following annual schedule is effective April 1, 2026.</p>
<table><caption>Elector Supplement</caption><tbody><tr><td>0 to 70,000</td><td>$12,970</td></tr></tbody></table>
<table><caption>Geographic Supplement</caption><tbody><tr><td>0 to 10,000 km²</td><td>–</td></tr></tbody></table>
<table class="mas-table3"><tbody><tr><td>Taiaiako'n–Parkdale–High Park</td><td>441,600</td><td>38,910</td><td>-</td><td>–</td><td>480,510</td><td>14,415</td><td>96,102</td></tr></tbody></table>`))
	if err != nil {
		t.Fatalf("create document: %v", err)
	}

	got, err := MembersOfficeBudget(doc, "https://example.test/budget")
	if err != nil {
		t.Fatalf("MembersOfficeBudget() error = %v", err)
	}
	want := types.MemberOfficeBudget{
		FiscalYear: 2026, EffectiveDate: "2026-04-01", SourceURL: "https://example.test/budget",
		ElectorSupplements:    []types.ElectorSupplement{{Electors: "0 to 70,000", Supplement: 12970}},
		GeographicSupplements: []types.GeographicSupplement{{AreaSqKM: "0 to 10,000 km²", Supplement: 0}},
		Budgets:               []types.ConstituencyBudget{{Constituency: "Taiaiako'n–Parkdale–High Park", BasicBudget: 441600, ElectorSupplement: 38910, GeographicSupplement: 0, ScheduleSupplement: 0, TotalMemberOperatingBudget: 480510, MiscExpendituresAccount: 14415, AdvertisingExpensesAccount: 96102}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("MembersOfficeBudget() = %#v, want %#v", got, want)
	}
}

func TestMembersOfficeBudgetRequiresEffectiveDate(t *testing.T) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(`<table><caption>Elector Supplement</caption></table>`))
	if err != nil {
		t.Fatalf("create document: %v", err)
	}
	if _, err := MembersOfficeBudget(doc, "https://example.test/budget"); err == nil {
		t.Fatal("MembersOfficeBudget() error = nil, want missing effective-date error")
	}
}

func TestBudgetInt(t *testing.T) {
	for _, test := range []struct {
		input string
		want  int64
		fail  bool
	}{
		{input: "$441,600", want: 441600},
		{input: "–", want: 0},
		{input: "invalid", fail: true},
	} {
		got, err := budgetInt(test.input)
		if test.fail {
			if err == nil {
				t.Fatalf("budgetInt(%q) error = nil, want error", test.input)
			}
			continue
		}
		if err != nil || got != test.want {
			t.Fatalf("budgetInt(%q) = %d, %v; want %d, nil", test.input, got, err, test.want)
		}
	}
}
