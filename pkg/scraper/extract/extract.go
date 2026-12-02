package extract

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/willondrik/hoc-spend/pkg/scraper/requests"
	"github.com/willondrik/hoc-spend/pkg/scraper/types"
)

type ExtractSvc struct {
	rm *requests.RequestManager
}

func NewSvc(rm *requests.RequestManager) *ExtractSvc {
	return &ExtractSvc{
		rm: rm,
	}
}

// Returns admin expenditure report data
func (s *ExtractSvc) AdminReports() (*http.Response, error) {
	const URL = "https://www.ourcommons.ca/proactivedisclosure/en/house-administration"

	resp, err := s.rm.Get(URL)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// AdminReportsByURL fetches one House Administration quarterly report page.
func (s *ExtractSvc) AdminReportsByURL(reportURL string) (*http.Response, error) {
	return s.rm.Get(reportURL)
}

// GetByURL fetches a known House of Commons source URL.
func (s *ExtractSvc) GetByURL(sourceURL string) (*http.Response, error) {
	return s.rm.Get(sourceURL)
}

// Returns officer expenditure report data
func (s *ExtractSvc) OfficerReports() (*http.Response, error) {
	const URL = "https://www.ourcommons.ca/proactivedisclosure/en/house-officers"

	resp, err := s.rm.Get(URL)
	if err != nil {
		return nil, err
	}

	return resp, err
}

// Returns Members of Parliament expenditure report data
func (s *ExtractSvc) MpReports() (*http.Response, error) {
	const URL = "https://www.ourcommons.ca/proactivedisclosure/en/members"

	resp, err := s.rm.Get(URL)
	if err != nil {
		return nil, err
	}

	return resp, nil
}

// MembersOfficeBudget fetches the current annual Members' Office Budget page.
func (s *ExtractSvc) MembersOfficeBudget() (*http.Response, error) {
	const URL = "https://www.ourcommons.ca/boie/en/by-laws-and-policies/mas/members-office-budget"
	return s.rm.Get(URL)
}

// Returns a Member of Parliament's profile URL
func (s *ExtractSvc) MpProfileUrl() (*http.Response, error) {
	const URL = "https://www.ourcommons.ca/Members/en/search"

	resp, err := s.rm.Get(URL)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// Returns a Member of Parliament's profile data
func (s *ExtractSvc) MpProfile(name types.PersonName) (*http.Response, error) {
	searchText := url.QueryEscape(fmt.Sprintf("%s %s", name.FirstName, name.LastName))
	url := fmt.Sprintf("https://www.ourcommons.ca/Members/en/search?searchText=%s&parliament=all", searchText)

	resp, err := s.rm.Get(url)
	if err != nil {
		return nil, err
	}

	return resp, nil
}

// SearchMPProfiles searches the House search-box API. The API supplies a
// canonical member resource that is stable enough to construct a public profile
// URL and separates serving from historical members.
func (s *ExtractSvc) SearchMPProfiles(name types.PersonName) ([]types.MPProfileSearchEntry, error) {
	searchText := strings.TrimSpace(stripHonorific(name.FirstName) + " " + name.LastName)
	if searchText == "" {
		return nil, fmt.Errorf("historical MP profile search requires a name")
	}
	response, err := s.rm.PostJSON("https://www.ourcommons.ca/Members/search/members", map[string]string{"searchText": searchText})
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	var payload struct {
		CurrentMembers []struct {
			FirstName          string `json:"firstName"`
			LastName           string `json:"lastName"`
			ConstituencyNameEn string `json:"constituencyNameEn"`
			MemberResource     string `json:"memberResource"`
		} `json:"currentMembers"`
		PastMembers []struct {
			FirstName          string `json:"firstName"`
			LastName           string `json:"lastName"`
			ConstituencyNameEn string `json:"constituencyNameEn"`
			MemberResource     string `json:"memberResource"`
		} `json:"pastMembers"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode historical MP profile search: %w", err)
	}
	entries := make([]types.MPProfileSearchEntry, 0, len(payload.CurrentMembers)+len(payload.PastMembers))
	appendMembers := func(members []struct {
		FirstName          string `json:"firstName"`
		LastName           string `json:"lastName"`
		ConstituencyNameEn string `json:"constituencyNameEn"`
		MemberResource     string `json:"memberResource"`
	}, isCurrent bool) {
		for _, member := range members {
			resource := strings.Trim(strings.TrimSpace(member.MemberResource), "/")
			if member.FirstName == "" || member.LastName == "" || member.ConstituencyNameEn == "" || resource == "" {
				continue
			}
			entries = append(entries, types.MPProfileSearchEntry{
				MPDirectoryEntry: types.MPDirectoryEntry{
					Name:         types.PersonName{FirstName: strings.TrimSpace(member.FirstName), LastName: strings.TrimSpace(member.LastName)},
					Constituency: strings.TrimSpace(member.ConstituencyNameEn),
					ProfileURL:   "https://www.ourcommons.ca/Members/en/" + resource,
				},
				IsCurrent: isCurrent,
			})
		}
	}
	appendMembers(payload.CurrentMembers, true)
	appendMembers(payload.PastMembers, false)
	return entries, nil
}

func stripHonorific(value string) string {
	value = strings.TrimSpace(value)
	for _, prefix := range []string{"The Right Hon.", "Right Hon.", "The Hon.", "Hon.", "The Honourable", "Honourable", "The Honorable", "Honorable"} {
		if len(value) > len(prefix) && strings.EqualFold(value[:len(prefix)], prefix) && value[len(prefix)] == ' ' {
			return strings.TrimSpace(value[len(prefix):])
		}
	}
	return value
}

// HistoricalMPProfiles searches the House search-box API and returns only past
// member results.
func (s *ExtractSvc) HistoricalMPProfiles(name types.PersonName) ([]types.MPDirectoryEntry, error) {
	results, err := s.SearchMPProfiles(name)
	if err != nil {
		return nil, err
	}
	entries := make([]types.MPDirectoryEntry, 0, len(results))
	for _, result := range results {
		if !result.IsCurrent {
			entries = append(entries, result.MPDirectoryEntry)
		}
	}
	return entries, nil
}

// MpProfileByURL fetches an exact MP profile URL discovered from the member directory.
func (s *ExtractSvc) MpProfileByURL(profileURL string) (*http.Response, error) {
	return s.rm.Get(profileURL)
}

// Returns raw Members of Parliament spending data
func (s *ExtractSvc) AllMpExpenses(h types.ExpenseURLs) (*types.RawExpenseResponses, error) {
	var (
		wg          sync.WaitGroup
		mu          sync.Mutex
		contract    *http.Response
		hospitality *http.Response
		travel      *http.Response
		errs        []error
	)

	wg.Add(3)
	go func() {
		defer wg.Done()
		if strings.TrimSpace(h.Contract) == "" {
			return
		}

		expenses, err := s.rm.Get(h.Contract)
		if err != nil {
			mu.Lock()
			errs = append(errs, err)
			mu.Unlock()
			return
		}
		contract = expenses
	}()

	go func() {
		defer wg.Done()
		if strings.TrimSpace(h.Hospitality) == "" {
			return
		}

		expenses, err := s.rm.Get(h.Hospitality)
		if err != nil {
			mu.Lock()
			errs = append(errs, err)
			mu.Unlock()
			return
		}
		hospitality = expenses
	}()

	go func() {
		defer wg.Done()
		if strings.TrimSpace(h.Travel) == "" {
			return
		}

		expenses, err := s.rm.Get(h.Travel)
		if err != nil {
			mu.Lock()
			errs = append(errs, err)
			mu.Unlock()
			return
		}
		travel = expenses
	}()

	wg.Wait()

	if len(errs) != 0 {
		for _, response := range []*http.Response{contract, hospitality, travel} {
			if response != nil && response.Body != nil {
				_ = response.Body.Close()
			}
		}
		return nil, fmt.Errorf("[EXTRACTION FAILED] %v", errs)
	}

	return &types.RawExpenseResponses{
		Contract:    contract,
		Hospitality: hospitality,
		Travel:      travel,
	}, nil
}
