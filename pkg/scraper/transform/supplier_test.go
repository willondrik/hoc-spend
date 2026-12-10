package transform

import (
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
)

func TestContractSupplierNormalizationAcrossDomains(t *testing.T) {
	t.Run("administration", func(t *testing.T) {
		suppliers := adminParseContractSuppliers("•  aMAZON  • NGP VAN Inc.")
		if got, want := strings.Join(suppliers, "|"), "Amazon|NGP VAN Inc."; got != want {
			t.Fatalf("admin suppliers = %q, want %q", got, want)
		}
	})

	t.Run("officer", func(t *testing.T) {
		doc := supplierDocument(t, `<table><tbody><tr><td>  aMAZON </td><td>Description</td><td>2026-01-01</td><td>$1.00</td></tr></tbody></table>`)
		entries, err := OfficerContractExpenses(doc)
		if err != nil {
			t.Fatalf("OfficerContractExpenses() error = %v", err)
		}
		if len(entries) != 1 || entries[0].Supplier != "Amazon" {
			t.Fatalf("officer entries = %#v, want normalized Amazon", entries)
		}
	})

	t.Run("mp", func(t *testing.T) {
		doc := supplierDocument(t, `<table><tbody><tr><td>  aMAZON </td><td>Description</td><td>2026-01-01</td><td>$1.00</td></tr></tbody></table>`)
		entries, err := MpContractExpenses(doc)
		if err != nil {
			t.Fatalf("MpContractExpenses() error = %v", err)
		}
		if len(entries) != 1 || entries[0].Supplier != "Amazon" {
			t.Fatalf("MP entries = %#v, want normalized Amazon", entries)
		}
	})
}

func TestAdministrationHospitalitySupplierNormalization(t *testing.T) {
	doc := supplierDocument(t, `<table class="table expenses table-striped" summary="Hospitality Events"><tbody>
		<tr><td>E-1</td><td>Host</td><td>Meeting</td><td>2026-01-01</td><td>$10.00</td></tr>
		<tr><td>
			<p aria-labelledby="Suppliers">  Canada Post – Postes Canada,   Mail Chimp </p>
			<p aria-labelledby="TotalAttendees">1</p>
		</td></tr>
	</tbody></table>`)

	expenses, err := AdminHospitalityExpenses(doc)
	if err != nil {
		t.Fatalf("AdminHospitalityExpenses() error = %v", err)
	}
	if len(expenses) != 1 {
		t.Fatalf("expense count = %d, want 1", len(expenses))
	}
	if got, want := strings.Join(expenses[0].Suppliers, "|"), "Canada Post / Postes Canada|Mailchimp"; got != want {
		t.Fatalf("hospitality suppliers = %q, want %q", got, want)
	}
}

func supplierDocument(t *testing.T, html string) *goquery.Document {
	t.Helper()
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(html))
	if err != nil {
		t.Fatalf("create document: %v", err)
	}
	return doc
}
