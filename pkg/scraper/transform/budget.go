package transform

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/PuerkitoBio/goquery"
	"github.com/willondrik/hoc-spend/pkg/scraper/types"
)

var budgetEffectiveDatePattern = regexp.MustCompile(`(?i)(?:effective\s+(?:on\s+)?|as\s+of\s+)([A-Z][a-z]+\s+\d{1,2},\s+\d{4})`)

// MembersOfficeBudget parses the current annual House Members' Office Budget
// page. The source overwrites this page annually, so its declared effective date
// is mandatory and identifies the immutable fiscal-year snapshot.
func MembersOfficeBudget(doc *goquery.Document, sourceURL string) (types.MemberOfficeBudget, error) {
	if doc == nil {
		return types.MemberOfficeBudget{}, fmt.Errorf("members office budget: document is nil")
	}
	matches := budgetEffectiveDatePattern.FindStringSubmatch(doc.Text())
	if len(matches) != 2 {
		return types.MemberOfficeBudget{}, fmt.Errorf("members office budget: source effective date was not found")
	}
	effectiveDate, err := time.Parse("January 2, 2006", matches[1])
	if err != nil {
		return types.MemberOfficeBudget{}, fmt.Errorf("members office budget: parse effective date %q: %w", matches[1], err)
	}
	result := types.MemberOfficeBudget{
		FiscalYear:    effectiveDate.Year(),
		EffectiveDate: effectiveDate.Format("2006-01-02"),
		SourceURL:     strings.TrimSpace(sourceURL),
	}
	if result.SourceURL == "" {
		return types.MemberOfficeBudget{}, fmt.Errorf("members office budget: source URL is required")
	}

	var parseErr error
	doc.Find("table").EachWithBreak(func(_ int, table *goquery.Selection) bool {
		caption := strings.ToLower(strings.TrimSpace(table.Find("caption").First().Text()))
		switch {
		case strings.Contains(caption, "elector supplement"):
			result.ElectorSupplements, parseErr = budgetElectorSupplements(table)
		case strings.Contains(caption, "geographic supplement"):
			result.GeographicSupplements, parseErr = budgetGeographicSupplements(table)
		case table.HasClass("mas-table3"):
			result.Budgets, parseErr = budgetConstituencies(table)
		}
		return parseErr == nil
	})
	if parseErr != nil {
		return types.MemberOfficeBudget{}, parseErr
	}
	if len(result.ElectorSupplements) == 0 || len(result.GeographicSupplements) == 0 || len(result.Budgets) == 0 {
		return types.MemberOfficeBudget{}, fmt.Errorf("members office budget: expected elector, geographic, and constituency tables")
	}
	return result, nil
}

func budgetElectorSupplements(table *goquery.Selection) ([]types.ElectorSupplement, error) {
	rows := make([]types.ElectorSupplement, 0)
	var parseErr error
	table.Find("tbody tr").EachWithBreak(func(index int, row *goquery.Selection) bool {
		cells := row.ChildrenFiltered("td")
		if cells.Length() != 2 {
			parseErr = fmt.Errorf("elector supplement row %d: expected 2 columns, got %d", index+1, cells.Length())
			return false
		}
		amount, err := budgetInt(cells.Eq(1).Text())
		if err != nil {
			parseErr = fmt.Errorf("elector supplement row %d: %w", index+1, err)
			return false
		}
		rows = append(rows, types.ElectorSupplement{Electors: strings.TrimSpace(cells.Eq(0).Text()), Supplement: amount})
		return true
	})
	return rows, parseErr
}

func budgetGeographicSupplements(table *goquery.Selection) ([]types.GeographicSupplement, error) {
	rows := make([]types.GeographicSupplement, 0)
	var parseErr error
	table.Find("tbody tr").EachWithBreak(func(index int, row *goquery.Selection) bool {
		cells := row.ChildrenFiltered("td")
		if cells.Length() != 2 {
			parseErr = fmt.Errorf("geographic supplement row %d: expected 2 columns, got %d", index+1, cells.Length())
			return false
		}
		amount, err := budgetInt(cells.Eq(1).Text())
		if err != nil {
			parseErr = fmt.Errorf("geographic supplement row %d: %w", index+1, err)
			return false
		}
		rows = append(rows, types.GeographicSupplement{AreaSqKM: strings.TrimSpace(cells.Eq(0).Text()), Supplement: amount})
		return true
	})
	return rows, parseErr
}

func budgetConstituencies(table *goquery.Selection) ([]types.ConstituencyBudget, error) {
	rows := make([]types.ConstituencyBudget, 0)
	var parseErr error
	table.Find("tbody tr").EachWithBreak(func(index int, row *goquery.Selection) bool {
		cells := row.ChildrenFiltered("td")
		if cells.Length() != 8 {
			parseErr = fmt.Errorf("constituency budget row %d: expected 8 columns, got %d", index+1, cells.Length())
			return false
		}
		amounts := make([]int64, 7)
		for column := range amounts {
			amounts[column], parseErr = budgetInt(cells.Eq(column + 1).Text())
			if parseErr != nil {
				parseErr = fmt.Errorf("constituency budget row %d, column %d: %w", index+1, column+2, parseErr)
				return false
			}
		}
		rows = append(rows, types.ConstituencyBudget{Constituency: strings.TrimSpace(cells.Eq(0).Text()), BasicBudget: amounts[0], ElectorSupplement: amounts[1], GeographicSupplement: amounts[2], ScheduleSupplement: amounts[3], TotalMemberOperatingBudget: amounts[4], MiscExpendituresAccount: amounts[5], AdvertisingExpensesAccount: amounts[6]})
		return true
	})
	return rows, parseErr
}

func budgetInt(value string) (int64, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "-" || trimmed == "–" || trimmed == "—" {
		return 0, nil
	}
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsDigit(r) || r == '-' {
			return r
		}
		return -1
	}, trimmed)
	if cleaned == "" || cleaned == "-" {
		return 0, fmt.Errorf("invalid integer %q", trimmed)
	}
	result, err := strconv.ParseInt(cleaned, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse integer %q: %w", trimmed, err)
	}
	return result, nil
}
