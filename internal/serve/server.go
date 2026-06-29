package serve

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/devenjarvis/lathe/internal/store"
	"github.com/devenjarvis/lathe/internal/voice"
)

//go:embed layout.html list.html components.html
var templateFS embed.FS

// styles.css is the entire design system (tokens + components). It's loaded
// once at startup and injected inline via the {{define "head"}} partial,
// mirroring how HighlightCSS is injected — no extra request, no FOUC.
//
//go:embed styles.css
var stylesCSS string

//go:embed static/mermaid.min.js
//go:embed static/katex.min.js static/katex-auto-render.min.js static/katex.min.css
//go:embed static/favicon.svg
//go:embed static/fonts/fraunces.woff2 static/fonts/newsreader.woff2 static/fonts/newsreader-italic.woff2 static/fonts/jetbrains-mono.woff2
//go:embed static/fonts/KaTeX_*.woff2
var staticFS embed.FS

// DefaultUserHeader is the request header consulted for the authenticated
// reader's username when per-user progress is in effect. It's the de-facto
// convention emitted by ingress auth proxies (nginx-ingress, oauth2-proxy), and
// is overridable via WithUserHeader / --user-header / $LATHE_USER_HEADER.
const DefaultUserHeader = "X-Forwarded-User"

// defaultUser is the progress bucket used when no username header is present —
// e.g. local single-user `lathe serve`, or an unauthenticated deployment.
const defaultUser = "default"

type Server struct {
	tutorialsDir string
	// readOnly is set when the tutorials directory can't be written to (e.g. a
	// Docker/Kubernetes :ro data mount). In that mode the destructive delete
	// endpoint is disabled and its UI hidden. It's probed once at startup — the
	// mount doesn't change under a running server.
	readOnly bool
	// progressDir, when set, relocates reading-progress storage off the
	// tutorials directory and onto a dedicated (separately mountable, writable)
	// volume, partitioned per user as <progressDir>/<user>/<slug>.json. Empty
	// keeps the legacy in-place layout (<tutorialsDir>/<slug>/progress.json),
	// which is single-user by nature.
	progressDir string
	// userHeader is the request header carrying the authenticated username for
	// per-user progress; empty disables the lookup (everyone is defaultUser).
	userHeader string
	// progressEnabled gates the whole reading-progress feature. When false,
	// progress is never saved OR displayed, regardless of where it would be
	// stored — distinct from "the store isn't writable". A deployment uses this
	// to turn progress fully off (otherwise, with no dedicated dir, it would fall
	// back to writable in-place storage in the tutorials dir).
	progressEnabled bool
	// progressWritable reports whether progress can be persisted: the tutorials
	// dir for in-place mode, or progressDir for dedicated mode (and always false
	// when progressEnabled is false). When false, the save-progress UI is hidden
	// and the endpoint no-ops cleanly.
	progressWritable bool
	layoutTmpl       *template.Template
	listTmpl         *template.Template
	highlightCSS     template.CSS
	designCSS        template.CSS
}

// Option configures a Server at construction. Options are applied before the
// filesystem-derived fields (readOnly, progressWritable) are probed.
type Option func(*Server)

// WithProgressDir stores reading progress under a dedicated directory (separate
// from the tutorials mount) and enables per-user partitioning. An empty dir is
// a no-op (in-place, single-user storage).
func WithProgressDir(dir string) Option {
	return func(s *Server) { s.progressDir = strings.TrimSpace(dir) }
}

// WithUserHeader sets the request header consulted for the reader's username.
// An empty header keeps everyone in the defaultUser bucket.
func WithUserHeader(header string) Option {
	return func(s *Server) { s.userHeader = strings.TrimSpace(header) }
}

// WithProgress turns the reading-progress feature on or off. Off means no save
// UI, no saving, and no saved-position display — even when the tutorials dir is
// writable (which would otherwise enable in-place progress).
func WithProgress(enabled bool) Option {
	return func(s *Server) { s.progressEnabled = enabled }
}

// dirWritable reports whether new files can be created in dir. Used once at
// startup to detect a read-only tutorials or progress mount.
func dirWritable(dir string) bool {
	if dir == "" {
		return false
	}
	f, err := os.CreateTemp(dir, ".lathe-writable-")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func NewServer(tutorialsDir string, opts ...Option) *Server {
	funcMap := template.FuncMap{
		"add":          func(a, b int) int { return a + b },
		"cardProgress": cardProgress,
	}
	// components.html is parsed into both template sets so its shared partials
	// ({{define "head"}}, "badge", "themeToggle") are available to each page.
	layoutTmpl := template.Must(template.New("layout.html").Funcs(funcMap).ParseFS(templateFS, "components.html", "layout.html"))
	listTmpl := template.Must(template.New("list.html").Funcs(funcMap).ParseFS(templateFS, "components.html", "list.html"))
	css, err := HighlightCSS()
	if err != nil {
		panic(fmt.Sprintf("lathe: failed to build syntax-highlight CSS: %v", err))
	}
	s := &Server{
		tutorialsDir:    tutorialsDir,
		userHeader:      DefaultUserHeader,
		progressEnabled: true,
		layoutTmpl:      layoutTmpl,
		listTmpl:        listTmpl,
		highlightCSS:    css,
		designCSS:       template.CSS(stylesCSS),
	}
	for _, o := range opts {
		o(s)
	}
	s.readOnly = !dirWritable(tutorialsDir)
	// Progress is writable when the feature is on AND its backing location is:
	// the dedicated volume in dedicated mode, otherwise the tutorials dir itself.
	switch {
	case !s.progressEnabled:
		s.progressWritable = false
	case s.progressDir != "":
		s.progressWritable = dirWritable(s.progressDir)
	default:
		s.progressWritable = !s.readOnly
	}
	return s
}

// ProgressWritable reports whether reading progress can be persisted. The CLI
// uses it to warn when an explicitly-configured progress dir came back
// non-writable (e.g. a Kubernetes PVC or host bind-mount not owned by the
// container user), which would otherwise silently disable progress saving.
func (s *Server) ProgressWritable() bool {
	return s.progressWritable
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_static/{name}", s.handleStatic)
	mux.HandleFunc("GET /{$}", s.handleList)
	mux.HandleFunc("GET /{slug}/", s.handleTutorial)
	mux.HandleFunc("GET /{slug}/{part}", s.handlePart)
	mux.HandleFunc("POST /-/delete/{slug}", s.handleDelete)
	mux.HandleFunc("POST /-/ask/{slug}/{part}", s.handleAsk)
	mux.HandleFunc("POST /-/progress/{slug}/{part}", s.handleProgress)
	mux.HandleFunc("POST /-/extend/{slug}", s.handleExtend)
	mux.HandleFunc("POST /-/verify/{slug}", s.handleVerify)
	return mux
}

// staticAssets whitelists the embedded files we expose under /_static/. Keeping
// it explicit means no embed.FS path can be coaxed out of the binary by an
// unexpected route — even though the {name} wildcard already can't contain a
// slash, this is the cheap belt-and-suspenders check.
var staticAssets = map[string]string{
	"mermaid.min.js":           "application/javascript; charset=utf-8",
	"katex.min.js":             "application/javascript; charset=utf-8",
	"katex-auto-render.min.js": "application/javascript; charset=utf-8",
	"katex.min.css":            "text/css; charset=utf-8",
	"favicon.svg":              "image/svg+xml",
	"fraunces.woff2":           "font/woff2",
	"newsreader.woff2":         "font/woff2",
	"newsreader-italic.woff2":  "font/woff2",
	"jetbrains-mono.woff2":     "font/woff2",
}

// The KaTeX math fonts join the whitelist from the embed FS itself rather than
// by hand-listing all 20: the //go:embed glob (static/fonts/KaTeX_*.woff2) is
// the explicit boundary, and reading it back keeps the whitelist in lockstep
// across KaTeX upgrades. The vendored katex.min.css references them flat
// (url(KaTeX_…)) so they resolve under the same /_static/<name>.woff2 route as
// the text fonts.
func init() {
	entries, err := staticFS.ReadDir("static/fonts")
	if err != nil {
		panic(fmt.Sprintf("lathe: embedded font dir unreadable: %v", err))
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "KaTeX_") && strings.HasSuffix(name, ".woff2") {
			staticAssets[name] = "font/woff2"
		}
	}
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	contentType, ok := staticAssets[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	// Fonts are served at flat /_static/<name>.woff2 (single-segment route,
	// whitelisted above) but live under static/fonts/ on disk.
	embedPath := "static/" + name
	if strings.HasSuffix(name, ".woff2") {
		embedPath = "static/fonts/" + name
	}
	data, err := staticFS.ReadFile(embedPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	_, _ = w.Write(data)
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	entries, err := os.ReadDir(s.tutorialsDir)
	if err != nil {
		http.Error(w, "could not read tutorials", http.StatusInternalServerError)
		return
	}
	user := s.requestUser(r)
	var tutorials []*store.Tutorial
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		tutDir := filepath.Join(s.tutorialsDir, e.Name())
		tut, err := store.ReadMetadata(tutDir)
		if err != nil {
			continue
		}
		// When progress is off, don't display any saved position (ReadMetadata
		// may have loaded an in-place one). In dedicated mode the sidecar isn't in
		// the tutorial dir, so load this reader's progress from the configured
		// store, standing in for whatever ReadMetadata found (or didn't) in-place.
		switch {
		case !s.progressEnabled:
			tut.Progress = nil
		case s.progressDir != "":
			tut.Progress = s.readProgress(tutDir, e.Name(), user)
		}
		tutorials = append(tutorials, tut)
	}
	// Flat, newest-first ordering — matches the previous within-group default so
	// the JS-off initial order is unchanged. The client sort control re-orders
	// from here.
	sort.SliceStable(tutorials, func(a, b int) bool {
		return tutorials[a].Created.After(tutorials[b].Created)
	})
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		type ProgressJSON struct {
			Slug     string        `json:"slug"`
			Progress *CardProgress `json:"progress"`
		}
		var list []ProgressJSON
		for _, tut := range tutorials {
			list = append(list, ProgressJSON{
				Slug:     tut.Slug,
				Progress: cardProgress(tut),
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(list)
		return
	}
	var buf bytes.Buffer
	if err := s.listTmpl.Execute(&buf, map[string]any{
		"Tutorials":    tutorials,
		"ReadOnly":     s.readOnly,
		"CSS":          s.designCSS,
		"HighlightCSS": s.highlightCSS,
	}); err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = buf.WriteTo(w)
}

func (s *Server) safeTutorialPath(parts ...string) (string, bool) {
	p := filepath.Join(append([]string{s.tutorialsDir}, parts...)...)
	if !strings.HasPrefix(p, s.tutorialsDir+string(filepath.Separator)) {
		return "", false
	}
	return p, true
}

func (s *Server) handleTutorial(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	tutDir, ok := s.safeTutorialPath(slug)
	if !ok {
		http.NotFound(w, r)
		return
	}
	tut, err := store.ReadMetadata(tutDir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.attachProgress(tut, tutDir, slug, r)
	// Any tutorial with parts (single or series) lives in part-NN.md files, not
	// index.md. Prefer a valid saved-progress part when one is saved, otherwise keep
	// the historical first-part redirect. The index.md fallback is only for
	// legacy tutorials that were never split into parts.
	if len(tut.Parts) > 0 {
		part := tut.Parts[0]
		if tut.Progress != nil && isKnownPart(tut, tut.Progress.Part) {
			part = tut.Progress.Part
		}
		http.Redirect(w, r, fmt.Sprintf("/%s/%s", slug, part), http.StatusFound)
		return
	}
	s.renderPart(w, tut, tutDir, "index.md")
}

func (s *Server) handlePart(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	part := r.PathValue("part")
	tutDir, ok := s.safeTutorialPath(slug)
	if !ok {
		http.NotFound(w, r)
		return
	}
	tut, err := store.ReadMetadata(tutDir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// Only render files the metadata declares as parts (plus the legacy
	// index.md fallback). Without this, the {part} route would happily read and
	// render any file in the tutorial dir — metadata.json, verify-result.json.
	if !isKnownPart(tut, part) {
		http.NotFound(w, r)
		return
	}
	s.attachProgress(tut, tutDir, slug, r)
	s.renderPart(w, tut, tutDir, part)
}

// isKnownPart reports whether part is one of the tutorial's declared parts or
// the legacy single-file index.md.
func isKnownPart(tut *store.Tutorial, part string) bool {
	// index.md is the legacy single-file fallback — valid only when the
	// tutorial was never split into parts (matching handleTutorial).
	if part == "index.md" {
		return len(tut.Parts) == 0
	}
	for _, p := range tut.Parts {
		if p == part {
			return true
		}
	}
	return false
}

// partIndex returns the 0-based position of part in tut.Parts, or -1 when the
// part is not found. Used by the cross-part monotonic guard to compare part
// ordering (lower index = earlier in the series).
func partIndex(tut *store.Tutorial, part string) int {
	for i, p := range tut.Parts {
		if p == part {
			return i
		}
	}
	return -1
}

// sameOrigin reports whether a state-changing request originated from a page
// served by this server. It rejects a *present* Origin or Referer that points
// elsewhere — the defense against CSRF, where another site (or a LAN device)
// POSTs to our predictable port. A request with neither header (e.g. curl, or a
// same-origin form POST that omits Origin) is allowed.
func sameOrigin(r *http.Request) bool {
	if origin := r.Header.Get("Origin"); origin != "" {
		return originAllowed(r, origin)
	}
	if ref := r.Header.Get("Referer"); ref != "" {
		return originAllowed(r, ref)
	}
	return true
}

// originAllowed accepts a state-changing request's Origin/Referer when it is
// same-origin — its host matches the host the page was served on (r.Host, which
// an ingress forwards as the external hostname) — or a loopback host (local
// `lathe serve`). This is what lets per-user progress saves work behind an
// ingress at a real hostname (e.g. https://lathe.example.com), while still
// rejecting a foreign site's Origin. (Requires the ingress to preserve the Host
// header, which nginx-ingress / oauth2-proxy do by default.)
func originAllowed(r *http.Request, raw string) bool {
	if isLocalOrigin(raw) {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return host != "" && host == requestHostname(r)
}

// isLocalOrigin reports whether a URL's host is loopback. We match on host
// rather than an exact port because the listen port is configurable (--port).
func isLocalOrigin(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// requestHostname is r.Host with any port stripped, for a port-agnostic
// same-origin comparison.
func requestHostname(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.Host); err == nil {
		return host
	}
	return r.Host
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	// A read-only tutorials mount makes deletion impossible by design; reject it
	// up front rather than attempting a RemoveAll that would fail mid-flight.
	if s.readOnly {
		http.Error(w, "server is read-only", http.StatusMethodNotAllowed)
		return
	}
	if !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	slug := r.PathValue("slug")
	tutDir, ok := s.safeTutorialPath(slug)
	if !ok {
		http.NotFound(w, r)
		return
	}
	info, err := os.Stat(tutDir)
	if err != nil || !info.IsDir() {
		http.NotFound(w, r)
		return
	}
	if err := os.RemoveAll(tutDir); err != nil {
		http.Error(w, "delete failed", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// SeriesEntry is a row in the "In this series" list rendered at the bottom of
// each series part. Title is precomputed from the part filename so the template
// doesn't need to call into the store package.
type SeriesEntry struct {
	Slug    string
	Title   string
	Number  int
	Current bool
}

func (s *Server) renderPart(w http.ResponseWriter, tut *store.Tutorial, tutDir, part string) {
	src, err := os.ReadFile(filepath.Join(tutDir, part))
	if err != nil {
		http.Error(w, "part not found", http.StatusNotFound)
		return
	}
	content, toc, err := RenderMarkdownWithTOC(src)
	if err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}

	var prevPart, nextPart, prevTitle, nextTitle string
	var prevNumber, nextNumber, currentNumber int
	var seriesTOC []SeriesEntry
	isLast := true
	if tut.IsSeries() {
		seriesTOC = make([]SeriesEntry, 0, len(tut.Parts))
		for i, p := range tut.Parts {
			seriesTOC = append(seriesTOC, SeriesEntry{
				Slug:    p,
				Title:   store.SlugToTitle(strings.TrimSuffix(p, ".md")),
				Number:  i + 1,
				Current: p == part,
			})
			if p == part {
				currentNumber = i + 1
				isLast = i == len(tut.Parts)-1
				if i > 0 {
					prevPart = tut.Parts[i-1]
					prevTitle = store.SlugToTitle(strings.TrimSuffix(prevPart, ".md"))
					prevNumber = i
				}
				if i < len(tut.Parts)-1 {
					nextPart = tut.Parts[i+1]
					nextTitle = store.SlugToTitle(strings.TrimSuffix(nextPart, ".md"))
					nextNumber = i + 2
				}
			}
		}
	}

	// Surface the verifier's recorded result. On failure it explains what broke
	// (part/step/error); on verified/skipped it carries the CheckedAt timestamp
	// we show as "Verified <date>". Best-effort: a missing or malformed
	// verify-result.json simply renders no panel and no date.
	var verifyResult *store.VerifyResult
	switch tut.Status {
	case store.StatusFailed, store.StatusVerified, store.StatusSkipped:
		if vr, err := store.ReadVerifyResult(tutDir); err == nil {
			verifyResult = vr
		}
	}

	// On verified/skipped, format the verifier's timestamp as a friendly date for
	// the "Verified <date>" provenance line. Best-effort: an unparseable or empty
	// CheckedAt simply yields no date.
	var verifiedDate string
	if verifyResult != nil && (tut.Status == store.StatusVerified || tut.Status == store.StatusSkipped) {
		if ts, err := time.Parse(time.RFC3339, verifyResult.CheckedAt); err == nil {
			verifiedDate = ts.Format("Jan 2, 2006")
		}
	}

	// Count inline [!UNVERIFIED] callouts so the page can flag, near the badge,
	// how many claims the author couldn't ground in a source. Derived at render
	// time from the rendered HTML, so it stays live as parts change with no
	// metadata bookkeeping.
	unverifiedCount := bytes.Count(content, []byte("callout-unverified"))

	// Render the voice spec body (markdown) for the byline's inline reveal.
	// Best-effort and only for voiced tutorials: a deleted/unresolvable custom
	// voice — or a spec that fails to render — yields empty HTML, so the byline
	// still shows the name but renders no <details>. Pre-feature tutorials (empty
	// Voice) get no reveal — the byline shows the model only, matching the old
	// footer behavior.
	var voiceSpec template.HTML
	if tut.Voice != "" {
		if v, err := voice.Resolve(tut.Voice); err == nil {
			if rendered, rerr := RenderMarkdown([]byte(v.Body())); rerr == nil {
				voiceSpec = template.HTML(rendered)
			}
		}
	}

	currentProgress := currentPartProgress(tut, part)

	// Compute the 1-based part number of the globally saved progress so the
	// client can perform a cheap cross-part monotonic check and avoid
	// unnecessary API calls when re-visiting an earlier part.
	savedPartNumber := 0
	if tut.Progress != nil {
		idx := partIndex(tut, tut.Progress.Part)
		if idx >= 0 {
			savedPartNumber = idx + 1
		}
	}

	var buf bytes.Buffer
	if err := s.layoutTmpl.Execute(&buf, map[string]any{
		"Title":             tut.Title,
		"Tutorial":          tut,
		"ReadOnly":          s.readOnly,
		"ProgressSaving":    s.progressWritable,
		"VerifyResult":      verifyResult,
		"VerifiedDate":      verifiedDate,
		"UnverifiedCount":   unverifiedCount,
		"VoiceSpec":         voiceSpec,
		"CurrentPart":       part,
		"CurrentProgress":   currentProgress,
		"CurrentPartNumber": currentNumber,
		"SavedPartNumber":   savedPartNumber,
		"TotalParts":        len(tut.Parts),
		"Content":           template.HTML(content),
		"CSS":               s.designCSS,
		"HighlightCSS":      s.highlightCSS,
		"PrevPart":          prevPart,
		"NextPart":          nextPart,
		"PrevTitle":         prevTitle,
		"NextTitle":         nextTitle,
		"PrevNumber":        prevNumber,
		"NextNumber":        nextNumber,
		"TOC":               toc,
		"SeriesTOC":         seriesTOC,
		"IsLastPart":        isLast,
		"NextPartNumber":    len(tut.Parts) + 1,
		"PendingPartNumber": pendingPartNumber(tut.PendingPart, len(tut.Parts)+1),
	}); err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = buf.WriteTo(w)
}

func pendingPartNumber(pendingPart string, fallback int) int {
	if pendingPart == "" {
		return fallback
	}
	s := strings.TrimSuffix(strings.TrimPrefix(pendingPart, "part-"), ".md")
	n, err := strconv.Atoi(s)
	if err != nil {
		return fallback
	}
	return n
}

func currentPartProgress(tut *store.Tutorial, part string) *store.Progress {
	if tut.Progress == nil || tut.Progress.Part != part {
		return nil
	}
	return tut.Progress
}
