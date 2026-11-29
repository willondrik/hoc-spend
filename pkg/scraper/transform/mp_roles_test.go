package transform

import (
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/willondrik/hoc-spend/pkg/scraper/requests"
	"github.com/willondrik/hoc-spend/pkg/scraper/types"
)

func TestMPDirectoryEntries(t *testing.T) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(`
<div class="ce-mip-mp-tile-container">
  <a class="ce-mip-mp-tile-link" href="/Members/en/jane-doe(42)"></a>
  <div class="ce-mip-mp-name">Jane Doe</div>
  <div class="ce-mip-mp-constituency">Example Riding</div>
</div>
<div class="ce-mip-mp-tile-container">
  <a class="ce-mip-mp-tile-link" href="/Members/en/missing-name(43)"></a>
  <div class="ce-mip-mp-constituency">Ignored Riding</div>
</div>`))
	if err != nil {
		t.Fatalf("new document: %v", err)
	}

	entries, err := MPDirectoryEntries(doc)
	if err != nil {
		t.Fatalf("MPDirectoryEntries() error = %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entry count = %d, want 1", len(entries))
	}
	if got, want := entries[0], (types.MPDirectoryEntry{
		Name:         types.PersonName{FirstName: "Jane", LastName: "Doe"},
		Constituency: "Example Riding",
		ProfileURL:   "https://www.ourcommons.ca/Members/en/jane-doe(42)",
	}); !reflect.DeepEqual(got, want) {
		t.Fatalf("MPDirectoryEntries() = %#v, want %#v", got, want)
	}
}

func TestProcessRolesAlwaysIncludesMemberOfParliament(t *testing.T) {
	tests := []struct {
		name string
		html string
		want []string
	}{
		{
			name: "no additional roles",
			html: `<div class="tab-content"></div>`,
			want: []string{"Member of Parliament"},
		},
		{
			name: "additional roles",
			html: `<div class="tab-content"><div class="ce-mip-roles"><div class="ce-mip-roles-list"><span>Standing Committee on Finance</span><span>Canada-France Inter-Parliamentary Association</span></div></div></div>`,
			want: []string{"Member of Parliament", "Standing Committee on Finance", "Canada-France Inter-Parliamentary Association"},
		},
		{
			name: "designation is not duplicated when supplied by source",
			html: `<div class="tab-content"><div class="ce-mip-roles"><div class="ce-mip-roles-list"><span>Member of Parliament</span><span>Standing Committee on Finance</span></div></div></div>`,
			want: []string{"Member of Parliament", "Standing Committee on Finance"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			doc, err := goquery.NewDocumentFromReader(strings.NewReader(test.html))
			if err != nil {
				t.Fatalf("create HTML document: %v", err)
			}

			got, err := processRoles(doc.Find(".tab-content"), true)
			if err != nil {
				t.Fatalf("processRoles returned an error: %v", err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("processRoles() = %#v; want %#v", got, test.want)
			}
		})
	}
}

func TestFormerMemberProfileDetectionAndRoles(t *testing.T) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(`
<div class="mip-mp-profile-former">
  <h2>Historical Information</h2>
  <b>Alain Therrien is no longer a Member of Parliament.</b>
</div>
<div class="tab-content">
  <div class="ce-mip-roles"><div class="ce-mip-roles-list"><span>Standing Committee on Finance</span></div></div>
</div>`))
	if err != nil {
		t.Fatalf("create HTML document: %v", err)
	}

	if !isFormerMember(doc) {
		t.Fatal("isFormerMember() = false, want true when historical-information banner is present")
	}
	roles, err := processRoles(doc.Find(".tab-content"), false)
	if err != nil {
		t.Fatalf("processRoles returned an error: %v", err)
	}
	if want := []string{"Standing Committee on Finance"}; !reflect.DeepEqual(roles, want) {
		t.Fatalf("former member roles = %#v, want %#v", roles, want)
	}
}

func TestFormerMemberProfileDetectionIgnoresOrdinaryProfile(t *testing.T) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(`<div class="ce-mip-mp-profile-container"></div>`))
	if err != nil {
		t.Fatalf("create HTML document: %v", err)
	}
	if isFormerMember(doc) {
		t.Fatal("isFormerMember() = true, want false without historical-information banner")
	}
}

func TestGetProfileMarksHistoricalProfileFormerAndDownloadsAvatar(t *testing.T) {
	const avatar = "former-member-avatar"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/avatar.jpg" {
			_, _ = w.Write([]byte(avatar))
			return
		}
		http.NotFound(w, request)
	}))
	defer server.Close()

	profileHTML := `<h1>Alain Therrien</h1>
<div class="mip-mp-profile-former"><h2>Historical Information</h2><b>Alain Therrien is no longer a Member of Parliament.</b></div>
<div class="ce-mip-mp-profile-container">
  <img class="ce-mip-mp-picture" src="` + server.URL + `/avatar.jpg" alt="Photo - Alain Therrien">
  <dl><dd>Bloc Québécois</dd><dd>La Prairie</dd><dd>Quebec</dd></dl>
</div>
<div class="tab-content"></div>`
	response := &http.Response{Body: io.NopCloser(strings.NewReader(profileHTML))}
	profile, err := GetProfileWithRequestManager(response, server.URL+"/profile", requests.NewRequestManagerWithClient(server.Client()))
	if err != nil {
		t.Fatalf("GetProfileWithRequestManager() error = %v", err)
	}
	if !profile.IsFormerMember {
		t.Fatal("profile.IsFormerMember = false, want true")
	}
	if containsString(profile.Roles, "Member of Parliament") {
		t.Fatalf("former member roles = %#v, must not include synthetic current-MP role", profile.Roles)
	}
	if got := string(profile.Avatar); got != avatar {
		t.Fatalf("profile avatar = %q, want %q", got, avatar)
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
