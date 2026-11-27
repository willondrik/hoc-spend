package utils

import (
	"testing"

	"github.com/willondrik/hoc-spend/pkg/scraper/types"
)

func TestReportYearUsesHouseFiscalYearStart(t *testing.T) {
	tests := []struct {
		name  string
		start string
		want  int
	}{
		{name: "first quarter", start: "2025-04-01", want: 2025},
		{name: "second quarter", start: "2025-07-01", want: 2025},
		{name: "third quarter", start: "2025-10-01", want: 2025},
		{name: "fourth quarter", start: "2026-01-01", want: 2025},
		{name: "next first quarter", start: "2026-04-01", want: 2026},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := ReportYear(types.DateRange{StartDate: test.start})
			if err != nil {
				t.Fatalf("ReportYear() error = %v", err)
			}
			if got != test.want {
				t.Fatalf("ReportYear() = %d, want %d", got, test.want)
			}
		})
	}
}

func TestReportYearRejectsMissingOrMalformedStartDate(t *testing.T) {
	for _, start := range []string{"", "not a date"} {
		if _, err := ReportYear(types.DateRange{StartDate: start}); err == nil {
			t.Fatalf("ReportYear(%q) error = nil, want error", start)
		}
	}
}
