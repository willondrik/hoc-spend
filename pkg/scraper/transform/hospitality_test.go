package transform

import (
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
)

func TestHospitalityCostPerPerson(t *testing.T) {
	t.Run("MP", func(t *testing.T) {
		doc := hospitalityDocument(t, `
			<table><tbody>
				<tr class="expenses-main-info"><td>2026-01-01</td><td>Ottawa</td><td>3</td><td>Meeting</td><td>$100.00</td></tr>
				<tr><td><div class="col-md-4">Reception</div><table><tbody></tbody></table></td></tr>
			</tbody></table>`)

		expenses, err := MpHospitalityExpenses(doc)
		if err != nil {
			t.Fatalf("MpHospitalityExpenses returned an error: %v", err)
		}
		if len(expenses) != 1 || expenses[0].CostPerPerson.StringFixed(2) != "33.33" {
			t.Fatalf("unexpected MP cost per person: %#v", expenses)
		}
	})

	t.Run("officer", func(t *testing.T) {
		doc := hospitalityDocument(t, `
			<table><tbody>
				<tr><td>2026-01-01</td><td>Ottawa</td><td>4</td><td>Meeting</td><td>$100.00</td></tr>
				<tr><td><table><tbody></tbody></table></td></tr>
			</tbody></table>`)

		expenses, err := OfficerHospitalityExpenses(doc)
		if err != nil {
			t.Fatalf("OfficerHospitalityExpenses returned an error: %v", err)
		}
		if len(expenses) != 1 || expenses[0].CostPerPerson.StringFixed(2) != "25.00" {
			t.Fatalf("unexpected officer cost per person: %#v", expenses)
		}
	})

	t.Run("administration", func(t *testing.T) {
		doc := hospitalityDocument(t, `
			<table class="table expenses table-striped" summary="Hospitality Events"><tbody>
				<tr><td>1</td><td>Host</td><td>Meeting</td><td>2026-01-01</td><td>$99.99</td></tr>
				<tr><td><p aria-labelledby="TotalAttendees">3</p></td></tr>
			</tbody></table>`)

		expenses, err := AdminHospitalityExpenses(doc)
		if err != nil {
			t.Fatalf("AdminHospitalityExpenses returned an error: %v", err)
		}
		if len(expenses) != 1 || expenses[0].CostPerPerson.StringFixed(2) != "33.33" {
			t.Fatalf("unexpected administration cost per person: %#v", expenses)
		}
	})
}

func TestHospitalityCostPerPersonWithoutAttendance(t *testing.T) {
	doc := hospitalityDocument(t, `
		<table><tbody>
			<tr class="expenses-main-info"><td>2026-01-01</td><td>Ottawa</td><td></td><td>Meeting</td><td>$100.00</td></tr>
			<tr><td><div class="col-md-4">Reception</div></td></tr>
		</tbody></table>`)

	expenses, err := MpHospitalityExpenses(doc)
	if err != nil {
		t.Fatalf("MpHospitalityExpenses returned an error: %v", err)
	}
	if len(expenses) != 1 || !expenses[0].CostPerPerson.IsZero() {
		t.Fatalf("cost per person should be zero when attendance is missing: %#v", expenses)
	}
}

func TestMpHospitalityExpensesParsesSupplierDetailRows(t *testing.T) {
	doc := hospitalityDocument(t, `
		<table><tbody>
			<tr class="expenses-main-info"><td>2026-05-01</td><td>Ottawa</td><td>2</td><td>Meeting</td><td>$20.00</td></tr>
			<tr><td><div class="col-md-4">Working meal</div><table><tbody>
				<tr><td>Doordash</td><td>$20.00</td></tr>
			</tbody></table></td></tr>
			<tr class="expenses-main-info"><td>2026-05-07</td><td>Ottawa</td><td>3</td><td>Meeting</td><td>$51.20</td></tr>
			<tr><td><div class="col-md-4">Working meal</div><table><tbody>
				<tr><td>Cafe de Source</td><td></td><td>35.41</td></tr>
				<tr><td>Little Victories Coffee Roasters</td><td></td><td>15.79</td></tr>
				<tr><td><strong>Total</strong></td><td></td><td>$51.20</td></tr>
			</tbody></table></td></tr>
		</tbody></table>`)

	expenses, err := MpHospitalityExpenses(doc)
	if err != nil {
		t.Fatalf("MpHospitalityExpenses returned an error: %v", err)
	}
	if len(expenses) != 2 {
		t.Fatalf("expense count = %d, want 2", len(expenses))
	}
	if got := expenses[0].Event.ExpenseItems; len(got) != 1 || got[0].Supplier != "Doordash" || got[0].Claim != "" || got[0].Cost.StringFixed(2) != "20.00" {
		t.Fatalf("single supplier items = %#v, want Doordash/$20.00", got)
	}
	if got := expenses[1].Event.ExpenseItems; len(got) != 2 || got[0].Supplier != "Cafe De Source" || got[0].Cost.StringFixed(2) != "35.41" || got[1].Supplier != "Little Victories Coffee Roasters" || got[1].Cost.StringFixed(2) != "15.79" {
		t.Fatalf("multi-supplier items = %#v, want Cafe de Source/$35.41 and Little Victories/$15.79", got)
	}
}

func TestMpHospitalityExpensesPreservesZeroDollarSupplierDetail(t *testing.T) {
	doc := hospitalityDocument(t, `
		<table><tbody>
			<tr class="expenses-main-info"><td>2026-03-23</td><td>Ottawa</td><td>10</td><td>Reception</td><td>$0.00</td></tr>
			<tr><td><div class="col-md-4">Reception</div><table><tbody>
				<tr><td>Eventbrite</td><td></td><td>0.00</td></tr>
				<tr><td><strong>Total</strong></td><td></td><td>$0.00</td></tr>
			</tbody></table></td></tr>
		</tbody></table>`)

	expenses, err := MpHospitalityExpenses(doc)
	if err != nil {
		t.Fatalf("MpHospitalityExpenses returned an error: %v", err)
	}
	if len(expenses) != 1 || len(expenses[0].Event.ExpenseItems) != 1 {
		t.Fatalf("expenses = %#v, want one zero-dollar supplier item", expenses)
	}
	item := expenses[0].Event.ExpenseItems[0]
	if item.Supplier != "Eventbrite" || !item.Cost.IsZero() {
		t.Fatalf("zero-dollar item = %#v, want Eventbrite/$0.00", item)
	}
}

func TestMpHospitalityExpensesReconcilesMalformedDetailRowsToDetailTotal(t *testing.T) {
	doc := hospitalityDocument(t, `
		<table><tbody>
			<tr class="expenses-main-info"><td>2025-06-10</td><td>Ottawa</td><td>3</td><td>Meeting</td><td>$120.76</td></tr>
			<tr><td><div class="col-md-4">Hosting a meeting</div><table><tbody>
				<tr><td>M0418832</td><td>Food Services House of Commons</td><td>$120.76</td></tr>
				<tr><td>M0418832</td><td>Food Services House of Commons</td><td>$152.33</td></tr>
				<tr><td><strong>Total</strong></td><td></td><td>$120.76</td></tr>
			</tbody></table></td></tr>
		</tbody></table>`)

	expenses, err := MpHospitalityExpenses(doc)
	if err != nil {
		t.Fatalf("MpHospitalityExpenses returned an error: %v", err)
	}
	if len(expenses) != 1 || len(expenses[0].Event.ExpenseItems) != 1 {
		t.Fatalf("expenses = %#v, want only the detail-total-matching item", expenses)
	}
	item := expenses[0].Event.ExpenseItems[0]
	if item.Claim != "M0418832" || item.Supplier != "Food Services House of Commons" || item.Cost.StringFixed(2) != "120.76" {
		t.Fatalf("reconciled item = %#v, want M0418832/Food Services/$120.76", item)
	}
}

func TestMpHospitalityExpensesAddsExplicitRemainderForMissingSourceDetail(t *testing.T) {
	doc := hospitalityDocument(t, `
		<table><tbody>
			<tr class="expenses-main-info"><td>2024-08-07</td><td>Shediac</td><td>250</td><td>Community event</td><td>$693.81</td></tr>
			<tr><td><div class="col-md-4">Community activity or event</div><table><tbody>
				<tr><td>M0389712</td><td>Dollarama</td><td>$32.50</td></tr>
				<tr><td>M0389712</td><td>Rossy</td><td>$17.98</td></tr>
				<tr><td>M0389712</td><td>Rossy</td><td>$13.98</td></tr>
				<tr><td>M0389712</td><td>Costco Wholesale</td><td>$410.00</td></tr>
				<tr><td>M0389712</td><td>Dollar Store</td><td>$18.00</td></tr>
				<tr><td><strong>Total</strong></td><td></td><td>$693.81</td></tr>
			</tbody></table></td></tr>
		</tbody></table>`)

	expenses, err := MpHospitalityExpenses(doc)
	if err != nil {
		t.Fatalf("MpHospitalityExpenses returned an error: %v", err)
	}
	if len(expenses) != 1 || len(expenses[0].Event.ExpenseItems) != 6 {
		t.Fatalf("expenses = %#v, want five source rows plus a remainder", expenses)
	}
	items := expenses[0].Event.ExpenseItems
	remainder := items[len(items)-1]
	if remainder.Supplier != "Unitemized Source Remainder" || remainder.Cost.StringFixed(2) != "201.35" {
		t.Fatalf("remainder = %#v, want explicit $201.35 source remainder", remainder)
	}
}

func hospitalityDocument(t *testing.T, html string) *goquery.Document {
	t.Helper()
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(html))
	if err != nil {
		t.Fatalf("create HTML document: %v", err)
	}
	return doc
}
