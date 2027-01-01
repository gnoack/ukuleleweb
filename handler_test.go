package ukuleleweb

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/peterbourgon/diskv/v3"
)

// noRedirectClient is an HTTP client that does not follow redirects.
var noRedirectClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func testServer(t *testing.T) *httptest.Server {
	t.Helper()
	h := NewServer(&Config{
		Store: diskv.New(diskv.Options{
			BasePath:     t.TempDir(),
			CacheSizeMax: 1024 * 1024,
		}),
	})
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func TestInvalidPageName(t *testing.T) {
	ts := testServer(t)

	for _, tt := range []struct {
		name, method, path string
	}{
		{"ViewInvalidPage", "GET", "/notapage"},
		{"EditInvalidPage", "GET", "/edit/notapage"},
		{"SaveInvalidPage", "POST", "/edit/notapage"},
		{"RawInvalidPage", "GET", "/notapage.md"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequest(tt.method, ts.URL+tt.path, nil)
			if err != nil {
				t.Fatalf("http.NewRequest(%q, %q): %v", tt.method, tt.path, err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("http.DefaultClient.Do(%s %s): %v", tt.method, tt.path, err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("Status code = %d, want %d", resp.StatusCode, http.StatusNotFound)
			}
		})
	}
}

func TestRootRedirectsToMainPage(t *testing.T) {
	ts := testServer(t)

	resp, err := noRedirectClient.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMovedPermanently {
		t.Errorf("Status code = %d, want %d", resp.StatusCode, http.StatusMovedPermanently)
	}
	if got := resp.Header.Get("Location"); got != "/MainPage" {
		t.Errorf("Location = %q, want %q", got, "/MainPage")
	}
}

func TestPreview(t *testing.T) {
	ts := testServer(t)

	resp, err := http.Post(ts.URL+"/preview", "text/plain", strings.NewReader("Hello *World*!"))
	if err != nil {
		t.Fatalf("POST /preview: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Status code = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("io.ReadAll: %v", err)
	}
	if got, want := string(body), "<p>Hello <em>World</em>!</p>\n"; got != want {
		t.Errorf("Body = %q, want %q", got, want)
	}
}

func TestSavePage(t *testing.T) {
	ts := testServer(t)

	resp, err := noRedirectClient.Post(ts.URL+"/edit/TestPage", "application/x-www-form-urlencoded", strings.NewReader("content=hello"))
	if err != nil {
		t.Fatalf("POST /edit/TestPage: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Errorf("Status code = %d, want %d", resp.StatusCode, http.StatusFound)
	}
	if got := resp.Header.Get("Location"); got != "/TestPage" {
		t.Errorf("Location = %q, want %q", got, "/TestPage")
	}

	// Verify the saved content is served back.
	resp, err = http.Get(ts.URL + "/TestPage")
	if err != nil {
		t.Fatalf("GET /TestPage: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("io.ReadAll: %v", err)
	}
	if !strings.Contains(string(body), "hello") {
		t.Errorf("GET /TestPage body does not contain saved content %q", "hello")
	}
}

func TestRawMarkdown(t *testing.T) {
	ts := testServer(t)

	// Save a page first.
	resp, err := noRedirectClient.Post(ts.URL+"/edit/TestPage", "application/x-www-form-urlencoded", strings.NewReader("content=Hello+*World*!"))
	if err != nil {
		t.Fatalf("POST /edit/TestPage: %v", err)
	}
	resp.Body.Close()

	// Fetch the raw markdown.
	resp, err = http.Get(ts.URL + "/TestPage.md")
	if err != nil {
		t.Fatalf("GET /TestPage.md: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Status code = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/markdown; charset=utf-8" {
		t.Errorf("Content-Type = %q, want %q", got, "text/markdown; charset=utf-8")
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("io.ReadAll: %v", err)
	}
	if got, want := string(body), "Hello *World*!"; got != want {
		t.Errorf("Body = %q, want %q", got, want)
	}
}

func TestContentNegotiationMarkdown(t *testing.T) {
	ts := testServer(t)

	resp, err := noRedirectClient.Post(ts.URL+"/edit/TestPage", "application/x-www-form-urlencoded", strings.NewReader("content=Hello+*World*!"))
	if err != nil {
		t.Fatalf("POST /edit/TestPage: %v", err)
	}
	resp.Body.Close()

	req, err := http.NewRequest("GET", ts.URL+"/TestPage", nil)
	if err != nil {
		t.Fatalf("http.NewRequest: %v", err)
	}
	req.Header.Set("Accept", "text/markdown")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /TestPage with Accept text/markdown: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Status code = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if got, want := resp.Header.Get("Content-Type"), "text/markdown; charset=utf-8"; got != want {
		t.Errorf("Content-Type = %q, want %q", got, want)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("io.ReadAll: %v", err)
	}
	if got, want := string(body), "Hello *World*!"; got != want {
		t.Errorf("Body = %q, want %q", got, want)
	}
}

func TestIsPageName(t *testing.T) {
	for _, pn := range []string{
		"PageName",
		"AlsoPageName",
		"WönderfülPägeNäme",
		// XXX: It's unclear to me why this is not recognized. Unicode shenanigans?
		// "ÄtschiBätschi",
	} {
		if !isPageName(pn) {
			t.Errorf("isPageName(%q) = false, want true", pn)
		}
	}
}

func TestIsNotPageName(t *testing.T) {
	for _, pn := range []string{
		"foo PageName bar",
		"/AlsoPageName/",
		"Oneword",
		"123",
	} {
		if isPageName(pn) {
			t.Errorf("isPageName(%q) = true, want false", pn)
		}
	}
}

func TestEditPageAutocompletePageNames(t *testing.T) {
	pageNamesRE := regexp.MustCompile(`<script id="page-names" type="application/json">(.*?)</script>`)

	store := diskv.New(diskv.Options{
		BasePath:     t.TempDir(),
		CacheSizeMax: 1024 * 1024,
	})
	ts := httptest.NewServer(NewServer(&Config{Store: store}))
	t.Cleanup(ts.Close)

	fetchNames := func(t *testing.T) []string {
		t.Helper()
		resp, err := http.Get(ts.URL + "/edit/MainPage")
		if err != nil {
			t.Fatalf("GET /edit/MainPage: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("Status code = %d, want %d", resp.StatusCode, http.StatusOK)
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("io.ReadAll: %v", err)
		}
		if !strings.Contains(string(body), `id="page-autocomplete"`) {
			t.Errorf("edit page missing #page-autocomplete listbox")
		}
		m := pageNamesRE.FindSubmatch(body)
		if m == nil {
			t.Fatalf("edit page missing #page-names JSON script")
		}
		var names []string
		if err := json.Unmarshal(m[1], &names); err != nil {
			t.Fatalf("json.Unmarshal(%q): %v", m[1], err)
		}
		return names
	}

	// Empty store emits [] rather than null.
	if got := fetchNames(t); got == nil || len(got) != 0 {
		t.Errorf("empty store page names = %#v, want non-nil empty slice", got)
	}

	// Populated store emits valid wiki page names sorted alphabetically and excludes invalid keys.
	for _, k := range []string{"ZebraPage", "AlphaPage", "MainPage", "notapage"} {
		if err := store.WriteString(k, "body"); err != nil {
			t.Fatalf("WriteString(%q): %v", k, err)
		}
	}
	want := []string{"AlphaPage", "MainPage", "ZebraPage"}
	if diff := cmp.Diff(want, fetchNames(t)); diff != "" {
		t.Errorf("page names mismatch (-want +got):\n%s", diff)
	}
}
