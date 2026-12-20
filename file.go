package main

import (
	"bytes"
	"html/template"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
)

type fileKind int

const (
	kindText fileKind = iota
	kindMarkdown
	kindHTML
	kindOpaque // images, PDFs, binaries: only ever served raw
)

var (
	markdownExt = map[string]bool{".md": true, ".markdown": true, ".mdown": true, ".mkd": true, ".mkdn": true}
	htmlExt     = map[string]bool{".html": true, ".htm": true, ".xhtml": true}
	opaqueExt   = map[string]bool{
		".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
		".avif": true, ".ico": true, ".bmp": true, ".tif": true, ".tiff": true,
		".pdf": true, ".mp4": true, ".webm": true, ".mp3": true, ".wav": true,
		".zip": true, ".gz": true, ".tar": true, ".woff": true, ".woff2": true,
		".ttf": true, ".otf": true, ".so": true, ".a": true, ".o": true,
		".exe": true, ".dll": true, ".class": true, ".jar": true, ".wasm": true,
	}
)

func classify(name string, size int64) fileKind {
	ext := strings.ToLower(path.Ext(name))
	switch {
	case opaqueExt[ext]:
		return kindOpaque
	case size > maxTextBytes:
		return kindOpaque
	case markdownExt[ext]:
		return kindMarkdown
	case htmlExt[ext]:
		return kindHTML
	}
	return kindText
}

// isBinary looks for a NUL byte in the leading bytes, the same heuristic git
// uses to decide a file has no textual diff.
func isBinary(b []byte) bool {
	if len(b) > 8000 {
		b = b[:8000]
	}
	return bytes.IndexByte(b, 0) >= 0
}

func (s *Server) serveFile(w http.ResponseWriter, r *http.Request, rel string, fi os.FileInfo, changedOnly bool) {
	repoRel := s.repoRel(rel)
	var entry Entry
	var isChanged bool
	if s.repo != nil && repoRel != "" {
		entry, isChanged = s.status().Changed[repoRel]
	}

	kind := classify(rel, fi.Size())

	// Which views this file supports, in tab order; the first is the default.
	var names []string
	switch kind {
	case kindMarkdown:
		names = []string{"rendered", "source"}
	case kindHTML:
		names = []string{"raw", "source"}
	case kindOpaque:
		names = []string{"raw"}
	default:
		names = []string{"source", "raw"}
	}
	if isChanged && kind != kindOpaque {
		names = append(names, "diff")
	}

	view := s.resolveView(w, r, names)

	if view == "raw" && kind != kindHTML && kind != kindOpaque {
		// "raw" on a text file means the plain bytes, not a download.
		s.serveRaw(w, r, rel, fi, "text/plain; charset=utf-8")
		return
	}
	if view == "raw" {
		s.serveRaw(w, r, rel, fi, "")
		return
	}
	if view == "diff" {
		s.serveDiff(w, r, rel, repoRel, entry, true, changedOnly)
		return
	}

	src, err := s.readFile(rel)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if isBinary(src) {
		s.serveRaw(w, r, rel, fi, "")
		return
	}

	var body template.HTML
	var bodyClass string
	switch view {
	case "rendered":
		body, err = s.rend.Markdown(src)
		bodyClass = "md"
	default:
		body, err = s.rend.Source(path.Base(rel), string(src))
		body = template.HTML(`<div class="source">`) + body + `</div>`
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	s.renderFilePage(w, r, rel, entry, isChanged, names, view, bodyClass, body, changedOnly)
}

// viewCookieName remembers that the reader is in diff mode.
const viewCookieName = "rsrv_view"

// resolveView picks which view to show. An explicit ?view= wins and is
// remembered, so that moving to another file through the tree or a listing —
// neither of which carries a view — stays in diff mode instead of dropping
// back to each file's own default.
//
// Only diff is sticky. It is a mode you are in, for as long as you are
// reviewing; rendered and source are per-file choices, and carrying "raw"
// across files would be actively unhelpful.
func (s *Server) resolveView(w http.ResponseWriter, r *http.Request, names []string) string {
	if v := r.URL.Query().Get("view"); v != "" {
		// A pinned review should never change the live viewer's preferences.
		if s.review == nil {
			value := ""
			if v == "diff" {
				value = "diff"
			}
			http.SetCookie(w, &http.Cookie{
				Name: viewCookieName, Value: value, Path: "/", MaxAge: 86400 * 30,
				SameSite: http.SameSiteLaxMode,
			})
		}
		if contains(names, v) {
			return v
		}
		return names[0]
	}
	if (s.review != nil || stickyDiff(r)) && contains(names, "diff") {
		return "diff"
	}
	return names[0]
}

func stickyDiff(r *http.Request) bool {
	c, err := r.Cookie(viewCookieName)
	return err == nil && c.Value == "diff"
}

func (s *Server) serveRaw(w http.ResponseWriter, r *http.Request, rel string, fi os.FileInfo, ctype string) {
	if ctype != "" {
		w.Header().Set("Content-Type", ctype)
	}
	if s.review != nil {
		// Git blobs are not seekable. Stream large objects directly instead
		// of allocating the entire file for each concurrent download.
		if fi.Size() > maxTextBytes {
			if typ := mime.TypeByExtension(path.Ext(rel)); typ != "" {
				w.Header().Set("Content-Type", typ)
			}
			w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
			if r.Method == http.MethodHead {
				return
			}
			cmd := exec.CommandContext(r.Context(), "git", "-C", s.repo.Root, "cat-file", "blob", s.review.files[rel].blob)
			cmd.Stdout = w
			if err := cmd.Run(); err != nil {
				panic(http.ErrAbortHandler)
			}
			return
		}
		b, err := s.readFile(rel)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, path.Base(rel), fi.ModTime(), bytes.NewReader(b))
		return
	}
	f, err := s.fsRoot.Open(rel)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	defer f.Close()
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, path.Base(rel), fi.ModTime(), f)
}

type diffData struct {
	OldLabel string
	NewLabel string
	Rows     []Row
}

// serveDiff renders the selected versions side by side. Every line of both
// versions is shown; only the tint distinguishes changed rows.
func (s *Server) serveDiff(w http.ResponseWriter, r *http.Request, rel, repoRel string, entry Entry, onDisk, changedOnly bool) {
	if s.repo == nil || repoRel == "" {
		http.Error(w, "not a git repository", http.StatusBadRequest)
		return
	}

	// A rename is diffed against the content at its original path.
	headPath := repoRel
	if entry.Orig != "" {
		headPath = entry.Orig
	}

	var oldSrc, newSrc []byte
	if s.review != nil {
		if entry.Code() != "A" {
			var err error
			oldSrc, err = s.repo.run("cat-file", "blob", s.review.base+":"+headPath)
			if err != nil {
				http.Error(w, "Cannot read base file", 500)
				return
			}
		}
	} else if !entry.Untracked() {
		if b, err := s.repo.HeadFile(headPath); err == nil {
			oldSrc = b
		}
	}
	if onDisk {
		var err error
		newSrc, err = s.readFile(rel)
		if err != nil {
			http.Error(w, "Cannot read target file", 500)
			return
		}
	}

	if isBinary(oldSrc) || isBinary(newSrc) {
		s.renderNotice(w, r, rel, entry, true, "Binary file — no textual diff.", changedOnly)
		return
	}

	oldLines := splitLines(string(oldSrc))
	newLines := splitLines(string(newSrc))

	// Very large files would mean tens of thousands of table rows; fall back to
	// git's own unified output rather than rendering a page nobody can scroll.
	if len(oldLines)+len(newLines) > s.maxDiffLines {
		s.serveUnified(w, r, rel, repoRel, entry, changedOnly)
		return
	}

	name := path.Base(rel)
	rows := buildRows(
		diffLines(oldLines, newLines),
		s.rend.Lines(name, string(oldSrc)),
		s.rend.Lines(name, string(newSrc)),
	)

	oldLabel, newLabel := "HEAD", "working tree"
	if c := s.review; c != nil {
		oldLabel, newLabel = c.baseLabel, c.target[:8]
	}
	if entry.Untracked() {
		oldLabel = "HEAD (untracked — no committed version)"
	} else if entry.Orig != "" {
		oldLabel += ": " + entry.Orig
	}
	if !onDisk {
		newLabel += " (deleted)"
	}

	body, err := s.exec("diff.html", diffData{OldLabel: oldLabel, NewLabel: newLabel, Rows: rows})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	s.renderFilePage(w, r, rel, entry, true, diffTabs(rel, !onDisk), "diff", "wide", body, changedOnly)
}

func diffTabs(rel string, deleted bool) []string {
	if deleted {
		return []string{"diff"}
	}
	if markdownExt[strings.ToLower(path.Ext(rel))] {
		return []string{"rendered", "source", "diff"}
	}
	return []string{"source", "raw", "diff"}
}

// serveUnified is the large-file fallback: git's unified diff, highlighted with
// chroma's diff lexer.
func (s *Server) serveUnified(w http.ResponseWriter, r *http.Request, rel, repoRel string, entry Entry, changedOnly bool) {
	var out []byte
	var err error
	if c := s.review; c != nil {
		args := []string{"--literal-pathspecs", "diff", "-M", c.base, c.target, "--", repoRel}
		if entry.Orig != "" {
			args = append(args, entry.Orig)
		}
		out, err = s.repo.run(args...)
	} else {
		out, err = s.repo.UnifiedDiff(repoRel)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	body, err := s.rend.Source("diff.diff", string(out))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	notice := template.HTML(`<p class="notice">File too large for the side-by-side view; showing the unified diff.</p>`)
	body = notice + `<div class="source">` + body + `</div>`
	s.renderFilePage(w, r, rel, entry, true, diffTabs(rel, entry.Deleted()), "diff", "", body, changedOnly)
}

func (s *Server) renderNotice(w http.ResponseWriter, r *http.Request, rel string, entry Entry, isChanged bool, msg string, changedOnly bool) {
	body := template.HTML(`<p class="notice">` + template.HTMLEscapeString(msg) + `</p>`)
	s.renderFilePage(w, r, rel, entry, isChanged, []string{"raw"}, "", "", body, changedOnly)
}

func (s *Server) renderFilePage(w http.ResponseWriter, r *http.Request, rel string, entry Entry, isChanged bool, names []string, active, bodyClass string, body template.HTML, changedOnly bool) {
	var tabs []viewTab
	if len(names) > 1 {
		for _, n := range names {
			tabs = append(tabs, viewTab{
				Name:   n,
				URL:    s.href(rel, url.Values{"view": {n}}),
				Active: n == active,
			})
		}
	}
	// In diff mode, an unchanged file would otherwise just quietly show its
	// default view, leaving no clue that the mode is still on.
	if (s.review != nil || stickyDiff(r)) && !contains(names, "diff") && !isChanged && s.repo != nil {
		tabs = append(tabs, viewTab{
			Name:     "diff",
			Disabled: true,
			Title:    "unchanged — nothing to diff",
		})
	}

	crumbs, leaf := s.crumbsFor(rel)
	p := page{
		Title:       leaf,
		Crumbs:      crumbs,
		Leaf:        leaf,
		Views:       tabs,
		Git:         s.repo != nil,
		ChangedOnly: changedOnly,
		ToggleURL:   toggleURL(r, changedOnly),
		BodyClass:   bodyClass,
		Body:        body,
		Tree:        s.buildTree(r, rel, changedOnly),
	}
	if isChanged {
		p.Badge, p.BadgeKind, p.BadgeLabel = badgeFor(entry)
	}
	s.render(w, r, p)
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
