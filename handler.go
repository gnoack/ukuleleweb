package ukuleleweb

import (
	"embed"
	"flag"
	"html/template"
	"io"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/peterbourgon/diskv/v3"
)

var (
	cssURL     = flag.String("brand.css_url", "/static/style.css", "The URL for the CSS file")
	faviconURL = flag.String("brand.favicon_url", "/static/favicon.svg", "The URL for the favicon")
)

//go:embed templates/*
var templateFiles embed.FS

var (
	baseTmpl = template.Must(template.New("layout").ParseFS(templateFiles, "templates/base/*.html"))
	PageTmpl = template.Must(template.Must(baseTmpl.Clone()).ParseFS(templateFiles, "templates/contents/page.html"))
	EditTmpl = template.Must(template.Must(baseTmpl.Clone()).ParseFS(templateFiles, "templates/contents/edit.html"))
)

type pageValues struct {
	Title         string
	PageName      string
	HTMLContent   template.HTML
	SourceContent string
	Error         string
	ReverseLinks  []string
	PageNames     []string
	FaviconURL    string
	CSSURL        string
}

type PageHandler struct {
	MainPage string
	D        *diskv.Diskv

	// A cached version of the reverse links.
	revLinksMu sync.RWMutex
	revLinks   map[string][]string
}

func (h *PageHandler) serveEdit(w http.ResponseWriter, r *http.Request) {
	pageName := r.PathValue("pageName")
	if !isPageName(pageName) {
		http.Error(w, "Invalid page name", http.StatusNotFound)
		return
	}
	content := contentValue(r)
	if content == "" {
		content = h.D.ReadString(pageName)
	}

	// Search engines do not need to index the edit page.
	w.Header().Set("X-Robots-Tag", "noindex")

	pv := h.newPageValues(pageName)
	pv.SourceContent = content
	pv.PageNames = h.allPageNames()
	if err := EditTmpl.Execute(w, pv); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (h *PageHandler) serveSave(w http.ResponseWriter, r *http.Request) {
	pageName := r.PathValue("pageName")
	if !isPageName(pageName) {
		http.Error(w, "Invalid page name", http.StatusNotFound)
		return
	}
	content := contentValue(r)
	err := h.D.WriteString(pageName, content)
	if err == nil {
		// TODO: Potentially do it in a background job?
		h.recalculateRevLinks()
		http.Redirect(w, r, "/"+pageName, http.StatusFound)
		return
	}

	// On error, render edit form with the error message.
	log.Printf("ERROR: diskv.WriteString(%q, ...): %v\n", pageName, err)
	w.WriteHeader(http.StatusInternalServerError)

	pv := h.newPageValues(pageName)
	pv.Error = "Internal error writing page"
	pv.SourceContent = content
	pv.PageNames = h.allPageNames()
	if err := EditTmpl.Execute(w, pv); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (h *PageHandler) serveRaw(w http.ResponseWriter, pageName string) {
	if !isPageName(pageName) {
		http.Error(w, "Invalid page name", http.StatusNotFound)
		return
	}
	content := h.D.ReadString(pageName)
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	io.WriteString(w, content)
}

// acceptsMarkdown reports whether the request's Accept header includes text/markdown.
// No registered media type has "text/markdown" as a substring, so Contains suffices.
func acceptsMarkdown(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "text/markdown")
}

func (h *PageHandler) serveView(w http.ResponseWriter, r *http.Request) {
	pageName := r.PathValue("pageName")
	if raw, ok := strings.CutSuffix(pageName, ".md"); ok {
		h.serveRaw(w, raw)
		return
	}
	if !isPageName(pageName) {
		http.Error(w, "Invalid page name", http.StatusNotFound)
		return
	}
	if acceptsMarkdown(r) {
		h.serveRaw(w, pageName)
		return
	}
	content := h.D.ReadString(pageName)
	rendered, err := RenderHTML(content)
	if err != nil {
		http.Error(w, "Failed to render markdown", http.StatusInternalServerError)
		return
	}

	pv := h.newPageValues(pageName)
	pv.HTMLContent = template.HTML(rendered)
	pv.ReverseLinks = h.reverseLinks(pageName)
	if err := PageTmpl.Execute(w, pv); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (h *PageHandler) newPageValues(pageName string) *pageValues {
	return &pageValues{
		Title:      ToTitle(pageName),
		PageName:   pageName,
		FaviconURL: *faviconURL,
		CSSURL:     *cssURL,
	}
}

func (h *PageHandler) allPageNames() []string {
	var names []string
	for p := range h.D.Keys(nil) {
		if isPageName(p) {
			names = append(names, p)
		}
	}
	sort.Strings(names)
	if names == nil {
		return []string{}
	}
	return names
}

func (h *PageHandler) reverseLinks(pagename string) []string {
	h.revLinksMu.RLock()
	defer h.revLinksMu.RUnlock()

	if h.revLinks == nil {
		// Recalculate at read only if not done before.
		// This should only happen on startup.
		h.revLinksMu.RUnlock()
		h.recalculateRevLinks()
		h.revLinksMu.RLock()
	}
	return h.revLinks[pagename]
}

func (h *PageHandler) recalculateRevLinks() {
	rl := AllReverseLinks(h.D)

	h.revLinksMu.Lock()
	defer h.revLinksMu.Unlock()
	h.revLinks = rl
}

var fullPageNameRE = regexp.MustCompile(`^` + pageNameRE.String() + `$`)

// isPageName returns true iff pn is a camel case page name.
func isPageName(pn string) bool {
	return fullPageNameRE.MatchString(pn)
}

// ToTitle turns a given page name into a human-readable title.
//
// This means that it inserts a space before every capital letter,
// except for the first one.
func ToTitle(pageName string) string {
	var bld strings.Builder
	bld.Grow(len(pageName) + 3)
	for pos, rn := range pageName {
		if unicode.IsUpper(rn) && pos > 0 {
			bld.WriteByte(' ')
		}
		// Guaranteed to not return errors.
		bld.WriteRune(rn)
	}
	return bld.String()
}

func contentValue(r *http.Request) string {
	return strings.ReplaceAll(r.FormValue("content"), "\r\n", "\n")
}

func previewHandler(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "Failed to read request body", http.StatusInternalServerError)
		return
	}
	rendered, err := RenderHTML(string(body))
	if err != nil {
		http.Error(w, "Failed to render markdown", http.StatusInternalServerError)
		return
	}
	w.Write([]byte(rendered))
}
