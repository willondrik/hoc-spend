package extract

import (
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/willondrik/hoc-spend/pkg/scraper/requests"
	"github.com/willondrik/hoc-spend/pkg/scraper/types"
)

func TestAllMpExpensesClosesSuccessfulResponsesWhenAnotherCategoryFails(t *testing.T) {
	var closed atomic.Int32
	manager := requests.NewRequestManagerWithClient(&http.Client{Transport: testRoundTripper(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/travel" {
			return nil, errors.New("network failure")
		}
		return &http.Response{
			Status:     "200 OK",
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       closingBody{ReadCloser: io.NopCloser(strings.NewReader("ok")), closed: &closed},
		}, nil
	})})
	manager.SetRetryDelay(func(time.Duration) {})

	service := NewSvc(manager)
	_, err := service.AllMpExpenses(types.ExpenseURLs{
		Contract:    "https://example.test/contracts",
		Hospitality: "https://example.test/hospitality",
		Travel:      "https://example.test/travel",
	})
	if err == nil {
		t.Fatal("AllMpExpenses() error = nil, want error")
	}
	if closed.Load() != 2 {
		t.Fatalf("closed successful response bodies = %d, want 2", closed.Load())
	}
}

func TestAllMpExpensesSkipsEmptyCategoryURLs(t *testing.T) {
	var requestCount atomic.Int32
	manager := requests.NewRequestManagerWithClient(&http.Client{Transport: testRoundTripper(func(*http.Request) (*http.Response, error) {
		requestCount.Add(1)
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)}, nil
	})})
	service := NewSvc(manager)

	responses, err := service.AllMpExpenses(types.ExpenseURLs{Travel: "https://example.test/travel"})
	if err != nil {
		t.Fatalf("AllMpExpenses() error = %v", err)
	}
	defer responses.Travel.Body.Close()
	if responses.Contract != nil || responses.Hospitality != nil || responses.Travel == nil {
		t.Fatalf("unexpected responses: %#v", responses)
	}
	if requestCount.Load() != 1 {
		t.Fatalf("requests = %d, want 1", requestCount.Load())
	}
}

func TestHistoricalMPProfilesPostsSearchTextAndReturnsPastMembers(t *testing.T) {
	manager := requests.NewRequestManagerWithClient(&http.Client{Transport: testRoundTripper(func(request *http.Request) (*http.Response, error) {
		if request.Method != http.MethodPost || request.URL.Path != "/Members/search/members" {
			t.Fatalf("request = %s %s, want POST /Members/search/members", request.Method, request.URL.Path)
		}
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Fatalf("read request body: %v", err)
		}
		if got, want := string(body), `{"searchText":"Alain Therrien"}`; got != want {
			t.Fatalf("request body = %s, want %s", got, want)
		}
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"pastMembers":[{"firstName":"Alain","lastName":"Therrien","constituencyNameEn":"La Prairie","memberResource":"Alain-Therrien(104783)"},{"firstName":"Ignored","lastName":"Member","constituencyNameEn":"","memberResource":""}]}`))}, nil
	})})
	service := NewSvc(manager)

	entries, err := service.HistoricalMPProfiles(types.PersonName{FirstName: "Alain", LastName: "Therrien"})
	if err != nil {
		t.Fatalf("HistoricalMPProfiles() error = %v", err)
	}
	want := []types.MPDirectoryEntry{{Name: types.PersonName{FirstName: "Alain", LastName: "Therrien"}, Constituency: "La Prairie", ProfileURL: "https://www.ourcommons.ca/Members/en/Alain-Therrien(104783)"}}
	if !reflect.DeepEqual(entries, want) {
		t.Fatalf("HistoricalMPProfiles() = %#v, want %#v", entries, want)
	}
}

func TestSearchMPProfilesStripsHonorificFromQuery(t *testing.T) {
	manager := requests.NewRequestManagerWithClient(&http.Client{Transport: testRoundTripper(func(request *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Fatalf("read request body: %v", err)
		}
		if got, want := string(body), `{"searchText":"Shafqat Ali"}`; got != want {
			t.Fatalf("request body = %s, want %s", got, want)
		}
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"currentMembers":[]}`))}, nil
	})})
	if _, err := NewSvc(manager).SearchMPProfiles(types.PersonName{FirstName: "Hon. Shafqat", LastName: "Ali"}); err != nil {
		t.Fatalf("SearchMPProfiles() error = %v", err)
	}
}

func TestMembersOfficeBudgetUsesOfficialURL(t *testing.T) {
	manager := requests.NewRequestManagerWithClient(&http.Client{Transport: testRoundTripper(func(request *http.Request) (*http.Response, error) {
		if request.Method != http.MethodGet || request.URL.String() != "https://www.ourcommons.ca/boie/en/by-laws-and-policies/mas/members-office-budget" {
			t.Fatalf("request = %s %s, want official members-office-budget URL", request.Method, request.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok"))}, nil
	})})
	response, err := NewSvc(manager).MembersOfficeBudget()
	if err != nil {
		t.Fatalf("MembersOfficeBudget() error = %v", err)
	}
	defer response.Body.Close()
}

type testRoundTripper func(*http.Request) (*http.Response, error)

func (fn testRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

type closingBody struct {
	io.ReadCloser
	closed *atomic.Int32
}

func (body closingBody) Close() error {
	body.closed.Add(1)
	return body.ReadCloser.Close()
}
