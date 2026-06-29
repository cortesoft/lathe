package serve

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/devenjarvis/lathe/internal/store"
)

const maxProgressBytes = 1024

// maxUserLen caps a username segment so a hostile header can't create an absurd
// path component.
const maxUserLen = 64

// errInvalidProgressPath is returned when a (user, slug) can't be resolved to a
// path safely contained under the progress root.
var errInvalidProgressPath = errors.New("invalid progress path")

func (s *Server) handleProgress(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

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
	if !isKnownPart(tut, part) {
		http.NotFound(w, r)
		return
	}

	var payload struct {
		Ratio     *float64 `json:"ratio"`
		HeadingID string   `json:"heading_id"`
		Auto      bool     `json:"auto"`
	}
	if !readJSONBody(w, r, maxProgressBytes, &payload) {
		return
	}
	if payload.Ratio == nil {
		http.Error(w, "ratio is required", http.StatusBadRequest)
		return
	}

	incoming := &store.Progress{
		Part:      part,
		Ratio:     clampRatio(*payload.Ratio),
		HeadingID: strings.TrimSpace(payload.HeadingID),
		UpdatedAt: time.Now().UTC(),
	}

	// When the progress location isn't writable (a read-only deployment with no
	// dedicated progress volume), persistence is off by design. The save UI is
	// hidden in that mode, so this only guards a stray direct POST: echo the
	// position back without writing rather than failing with a 500.
	if !s.progressWritable {
		writeProgressResult(w, incoming)
		return
	}

	user := s.requestUser(r)

	// Cross-part monotonic guard: only auto-saves are prevented from
	// regressing progress. Manual saves (payload.Auto == false) are an
	// explicit user action and always write through.
	if payload.Auto {
		if existing := s.readProgress(tutDir, slug, user); existing != nil {
			existingIdx := partIndex(tut, existing.Part)
			incomingIdx := partIndex(tut, incoming.Part)
			if existingIdx >= 0 && incomingIdx >= 0 {
				if incomingIdx < existingIdx {
					// Viewing an earlier part — don't regress.
					writeProgressResult(w, existing)
					return
				}
				if incomingIdx == existingIdx && incoming.Ratio <= existing.Ratio {
					// Same part but not advancing — don't regress.
					writeProgressResult(w, existing)
					return
				}
			}
		}
	}

	if err := s.writeProgress(tutDir, slug, user, incoming); err != nil {
		http.Error(w, "write progress", http.StatusInternalServerError)
		return
	}

	writeProgressResult(w, incoming)
}

// writeProgressResult writes the saved-progress JSON envelope the client reads
// back after a save (or a no-op save).
func writeProgressResult(w http.ResponseWriter, p *store.Progress) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Progress *store.Progress `json:"progress"`
	}{Progress: p})
}

// attachProgress replaces tut.Progress with this reader's stored progress when a
// dedicated progress dir is configured. In legacy in-place mode it's a no-op —
// ReadMetadata already loaded the single in-tutorial progress.json.
func (s *Server) attachProgress(tut *store.Tutorial, tutDir, slug string, r *http.Request) {
	if !s.progressEnabled {
		tut.Progress = nil // off: never display a saved position
		return
	}
	if s.progressDir == "" {
		return
	}
	tut.Progress = s.readProgress(tutDir, slug, s.requestUser(r))
}

// requestUser resolves the authenticated reader's identity from the configured
// header (typically set by an ingress auth proxy) and sanitizes it to a single
// safe path segment so it can name a per-user progress directory. An absent or
// blank value — or no configured header — falls back to defaultUser. Note that
// header-based identity is only as trustworthy as the network path: the ingress
// must strip any client-supplied copy of the header.
func (s *Server) requestUser(r *http.Request) string {
	name := ""
	if s.userHeader != "" {
		name = r.Header.Get(s.userHeader)
	}
	return sanitizeUser(name)
}

// sanitizeUser reduces a raw username to a safe single path segment: it keeps
// [A-Za-z0-9._@-], drops everything else (slashes, spaces, control bytes), and
// maps an empty or all-dots result (""/"."/"..") to defaultUser — so a spoofed
// header can't traverse out of the progress root.
func sanitizeUser(name string) string {
	name = strings.TrimSpace(name)
	if len(name) > maxUserLen {
		name = name[:maxUserLen]
	}
	var b strings.Builder
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == '@':
			b.WriteRune(c)
		}
	}
	cleaned := b.String()
	if cleaned == "" || strings.Trim(cleaned, ".") == "" {
		return defaultUser
	}
	return cleaned
}

// progressFile resolves the on-disk path of the progress sidecar for a reader
// and tutorial, plus whether the path is valid. In legacy in-place mode it's
// <tutorialsDir>/<slug>/progress.json (single user). In dedicated mode it's
// <progressDir>/<user>/<slug>.json on the separate writable volume; the
// containment check defends against a slug that escapes the per-user dir.
func (s *Server) progressFile(tutDir, slug, user string) (string, bool) {
	if s.progressDir == "" {
		return filepath.Join(tutDir, "progress.json"), true
	}
	base := filepath.Join(s.progressDir, user)
	p := filepath.Join(base, slug+".json")
	if !strings.HasPrefix(p, base+string(filepath.Separator)) {
		return "", false
	}
	return p, true
}

// readProgress loads a reader's progress for a tutorial, returning nil when it's
// absent, unreadable, or the path is invalid (best-effort, mirroring how the
// in-place progress is read).
func (s *Server) readProgress(tutDir, slug, user string) *store.Progress {
	path, ok := s.progressFile(tutDir, slug, user)
	if !ok {
		return nil
	}
	prog, err := store.ReadProgressAt(path)
	if err != nil {
		return nil
	}
	return prog
}

// writeProgress persists a reader's progress for a tutorial.
func (s *Server) writeProgress(tutDir, slug, user string, prog *store.Progress) error {
	path, ok := s.progressFile(tutDir, slug, user)
	if !ok {
		return errInvalidProgressPath
	}
	return store.WriteProgressAt(path, prog)
}
