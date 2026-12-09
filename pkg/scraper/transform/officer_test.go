package transform

import (
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/shopspring/decimal"
	"github.com/willondrik/hoc-spend/pkg/scraper/types"
)

func TestOfficersSkipsRowsWithoutAPersonName(t *testing.T) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(`
		<table><tbody>
			<tr class="expenses-main-info"><td>Invalid name</td><td>Role</td><td></td><td>$1.00</td><td>$0.00</td><td>$0.00</td><td>$0.00</td></tr>
			<tr class="expenses-main-info"><td>Doe, Jane</td><td>Role</td><td></td><td>$1.00</td><td>$0.00</td><td>$0.00</td><td>$0.00</td></tr>
		</tbody></table>`))
	if err != nil {
		t.Fatalf("create document: %v", err)
	}

	officers, err := Officers(doc, 2025, types.DateRange{}, 4)
	if err != nil {
		t.Fatalf("Officers() error = %v", err)
	}
	if len(officers) != 1 || officers[0].Name.FirstName != "Jane" || officers[0].Name.LastName != "Doe" {
		t.Fatalf("Officers() = %#v, want only Jane Doe", officers)
	}
}

func TestOfficersStripHonorificsFromSummaryNames(t *testing.T) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(`
		<table><tbody>
			<tr class="expenses-main-info"><td>Right Hon. Doe, Jane</td><td>Role</td><td></td><td>$1.00</td><td>$0.00</td><td>$0.00</td><td>$0.00</td></tr>
			<tr class="expenses-main-info"><td>Hon. Smith, John</td><td>Role</td><td></td><td>$1.00</td><td>$0.00</td><td>$0.00</td><td>$0.00</td></tr>
		</tbody></table>`))
	if err != nil {
		t.Fatalf("create document: %v", err)
	}

	officers, err := Officers(doc, 2025, types.DateRange{}, 4)
	if err != nil {
		t.Fatalf("Officers() error = %v", err)
	}
	if len(officers) != 2 {
		t.Fatalf("officer rows = %d, want 2", len(officers))
	}
	for index, want := range []types.PersonName{{FirstName: "Jane", LastName: "Doe"}, {FirstName: "John", LastName: "Smith"}} {
		if officers[index].Name != want {
			t.Fatalf("officer[%d] name = %#v, want %#v", index, officers[index].Name, want)
		}
	}
}

func TestOfficersPreservesRepeatedPeopleInDistinctRoles(t *testing.T) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(`
		<table><tbody>
			<tr class="expenses-main-info"><td>Hon. Scheer, Andrew</td><td>Leader, Official Opposition</td><td>Conservative</td><td>$808,492.14</td><td>$0.00</td><td>$0.00</td><td>$64,383.36</td></tr>
			<tr class="expenses-main-info"><td>Hon. Scheer, Andrew</td><td>Stornoway</td><td>Conservative</td><td>$36,488.70</td><td>$0.00</td><td>$0.00</td><td>$0.00</td></tr>
			<tr class="expenses-main-info"><td>Hon. Scheer, Andrew</td><td>National Caucus Research Office, Official Opposition</td><td>Conservative</td><td>$557,359.22</td><td>$0.00</td><td>$0.00</td><td>$9,888.99</td></tr>
			<tr class="expenses-main-info"><td>Hon. Kayabaga, Arielle</td><td>House Leader, Government</td><td>Liberal</td><td>($1,609.93)</td><td>$0.00</td><td>$0.00</td><td>$0.00</td></tr>
		</tbody></table>`))
	if err != nil {
		t.Fatalf("create document: %v", err)
	}

	officers, err := Officers(doc, 2025, types.DateRange{StartDate: "2025-07-01", EndDate: "2025-09-30"}, 2)
	if err != nil {
		t.Fatalf("Officers() error = %v", err)
	}
	if len(officers) != 4 {
		t.Fatalf("officer rows = %d, want all 4 person-role assignments", len(officers))
	}

	for index, want := range []struct {
		role     string
		salaries decimal.Decimal
	}{
		{role: "Leader, Official Opposition", salaries: decimal.RequireFromString("808492.14")},
		{role: "Stornoway", salaries: decimal.RequireFromString("36488.70")},
		{role: "National Caucus Research Office, Official Opposition", salaries: decimal.RequireFromString("557359.22")},
		{role: "House Leader, Government", salaries: decimal.RequireFromString("-1609.93")},
	} {
		if officers[index].Role != want.role || !officers[index].Salaries.Equal(want.salaries) {
			t.Fatalf("officer[%d] = role=%q salaries=%s, want role=%q salaries=%s", index, officers[index].Role, officers[index].Salaries, want.role, want.salaries)
		}
	}
}
