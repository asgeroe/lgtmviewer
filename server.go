package main

import (
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

//go:embed assets
var assetFS embed.FS

const (
	assetPrefix  = "/__rsrv"
	maxTextBytes = 8 << 20 // above this a file is streamed raw, never highlighted
	cookieName   = "rsrv_changed"
)

type Server struct {
	root         string
	fsRoot       *os.Root
	repo         *Repo
	rend         *Renderer
	tpl          *template.Template
	light        string // -theme, the default when no cookie is set
	dark         string // -dark-theme
	cssCache     *cache[[]byte]
	maxDiffLines int
	refresh      time.Duration // how often an open page polls for changes; 0 disables
	reviews      *cache[*comparison]
	review       *comparison // set only on a request-local copy
}

func NewServer(root string, light, dark string, maxDiffLines int, refresh time.Duration) (*Server, error) {
	fsRoot, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	if !validStyle(light) {
		light = "github"
	}
	if !validStyle(dark) {
		dark = "github-dark"
	}
	rend := NewRenderer()
	tpl, err := template.ParseFS(assetFS, "assets/*.html")
	if err != nil {
		return nil, err
	}
	return &Server{
		root:         root,
		fsRoot:       fsRoot,
		repo:         OpenRepo(root),
		rend:         rend,
		tpl:          tpl,
		light:        light,
		dark:         dark,
		cssCache:     newCache[[]byte](24),
		maxDiffLines: maxDiffLines,
		refresh:      refresh,
		reviews:      newCache[*comparison](4),
	}, nil
}

// ---------- page scaffolding ----------

type crumb struct{ Name, URL string }

type viewTab struct {
	Name     string
	URL      string
	Active   bool
	Disabled bool
	Title    string
}

type page struct {
	Title       string
	AssetPrefix string
	Crumbs      []crumb
	Leaf        string
	Badge       string
	BadgeKind   string
	BadgeLabel  string
	Views       []viewTab
	Git         bool
	ChangedOnly bool
	ToggleURL   string
	BodyClass   string
	Body        template.HTML
	Tree        []treeNode
	Theme       themePrefs
	Refresh     refreshInfo

	ReviewPrefix string
	Comparison   string
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, p page) {
	p.AssetPrefix = assetPrefix
	p.Theme = s.prefs(r)
	if c := s.review; c != nil {
		p.ReviewPrefix = c.prefix
		p.Comparison = c.baseLabel + " → " + c.target[:8]
	}
	p.Refresh = s.refreshFor(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	if err := s.tpl.ExecuteTemplate(w, "base.html", p); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) href(rel string, q url.Values) string {
	u := url.URL{Path: "/" + rel}
	if s.review != nil {
		u.Path = s.review.prefix + u.Path
	}
	if len(q) > 0 {
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func (s *Server) crumbsFor(rel string) ([]crumb, string) {
	rootName := filepath.Base(s.root)
	if rel == "." || rel == "" {
		return nil, rootName
	}
	parts := strings.Split(rel, "/")
	crumbs := []crumb{{Name: rootName, URL: s.href("", nil)}}
	for i := 0; i < len(parts)-1; i++ {
		crumbs = append(crumbs, crumb{
			Name: parts[i],
			URL:  s.href(strings.Join(parts[:i+1], "/"), nil),
		})
	}
	return crumbs, parts[len(parts)-1]
}

// changedOnly reads the filter state from the query string, falling back to the
// cookie. An explicit query value is sticky so the setting survives navigation
// without having to thread a parameter through every link.
func (s *Server) changedOnly(w http.ResponseWriter, r *http.Request) bool {
	name := cookieName
	if s.review != nil {
		name += "_review"
	}
	if v := r.URL.Query().Get("changed"); v != "" {
		on := v == "1"
		http.SetCookie(w, &http.Cookie{
			Name: name, Value: v, Path: "/", MaxAge: 86400 * 30,
			SameSite: http.SameSiteLaxMode,
		})
		return on
	}
	if c, err := r.Cookie(name); err == nil {
		return c.Value == "1"
	}
	return s.review != nil
}

// repoRel maps a path under the serve root to its repository-relative form.
func (s *Server) repoRel(rel string) string {
	if s.repo == nil {
		return ""
	}
	abs := filepath.Join(s.root, filepath.FromSlash(rel))
	r, err := filepath.Rel(s.repo.Root, abs)
	if err != nil || strings.HasPrefix(r, "..") {
		return ""
	}
	return filepath.ToSlash(r)
}

// ignoredIn reports which of a directory's entries git ignores, keyed by
// repo-relative path. Git is asked once about this directory's entries,
// rather than for every ignored path in the repository.
func (s *Server) ignoredIn(dirRepoRel string, dirents []fs.DirEntry) map[string]bool {
	if s.repo == nil || s.review != nil || dirRepoRel == "" {
		return map[string]bool{}
	}
	probe := make([]string, 0, len(dirents))
	for _, d := range dirents {
		probe = append(probe, path.Join(dirRepoRel, d.Name()))
	}
	return s.repo.IgnoredIn(dirRepoRel, probe)
}

func badgeFor(e Entry) (code, kind, label string) {
	code = e.Code()
	kind = strings.ToLower(code)
	if kind == "?" {
		kind = "q"
	}
	if e.Staged() {
		kind += " staged"
	}
	return code, kind, e.Label()
}

// ---------- routing ----------

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	upath := path.Clean("/" + r.URL.Path)
	if s.repo != nil && upath == assetPrefix+"/compare" {
		s.serveCompare(w, r)
		return
	}
	if s.repo != nil && strings.HasPrefix(upath, reviewPrefix) {
		base, rest, _ := strings.Cut(strings.TrimPrefix(upath, reviewPrefix), "/")
		target, rel, _ := strings.Cut(rest, "/")
		if !objectID.MatchString(base) || !objectID.MatchString(target) {
			http.NotFound(w, r)
			return
		}
		c, err := s.loadComparison(base, target)
		if err != nil {
			http.Error(w, "Comparison unavailable", http.StatusNotFound)
			return
		}
		local := *s
		local.review, local.refresh = c, 0
		s = &local
		if rel == assetPrefix[1:]+"/tree" {
			s.serveTree(w, r)
			return
		}
		upath = "/" + rel
	} else if upath == assetPrefix || strings.HasPrefix(upath, assetPrefix+"/") {
		name := strings.TrimPrefix(upath, assetPrefix+"/")
		switch name {
		case "tree":
			s.serveTree(w, r)
			return
		case "syntax.css":
			s.serveSyntaxCSS(w, r)
			return
		case "themes":
			s.serveThemes(w, r)
			return
		case "stamp":
			s.serveStamp(w, r)
			return
		}
		s.serveAsset(w, r, name)
		return
	}

	rel := strings.TrimPrefix(upath, "/")
	if rel == "" {
		rel = "."
	}
	r = s.withStamp(r, rel)
	changed := s.changedOnly(w, r)

	fi, err := s.stat(rel)
	if err != nil {
		// A path git knows about but that is no longer on disk is still worth
		// serving: the diff view shows what was deleted.
		if repoRel := s.repoRel(rel); repoRel != "" {
			if e, ok := s.status().Changed[repoRel]; ok && e.Deleted() {
				s.serveDiff(w, r, rel, repoRel, e, false, changed)
				return
			}
		}
		http.Error(w, "not found: "+rel, http.StatusNotFound)
		return
	}

	if fi.IsDir() {
		s.serveDir(w, r, rel, changed)
		return
	}
	s.serveFile(w, r, rel, fi, changed)
}

func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request, name string) {
	w.Header().Set("Cache-Control", "no-cache")
	switch name {
	case "app.css", "app.js":
		b, err := assetFS.ReadFile("assets/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(name, ".js") {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		} else {
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
		}
		w.Write(b)
	default:
		http.NotFound(w, r)
	}
}

// ---------- directory listing ----------

type listEntry struct {
	Name       string
	URL        string
	Size       string
	Badge      string
	BadgeKind  string
	BadgeLabel string
	Gone       bool // in HEAD but deleted from the worktree
	isDir      bool
}

type listData struct {
	Entries []listEntry
	Empty   string
	Readme  template.HTML
}

func (s *Server) serveDir(w http.ResponseWriter, r *http.Request, rel string, changedOnly bool) {
	dirents, err := s.readDir(rel)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	dirRepoRel := s.repoRel(rel)
	var status *Status
	if s.repo != nil {
		status = s.status()
	}

	ignored := s.ignoredIn(dirRepoRel, dirents)

	var entries []listEntry
	seen := map[string]bool{}
	for _, d := range dirents {
		name := d.Name()
		if name == ".git" {
			continue
		}
		childRel := path.Join(rel, name)
		if rel == "." {
			childRel = name
		}
		childRepoRel := path.Join(dirRepoRel, name)
		if dirRepoRel == "" {
			childRepoRel = ""
		}
		if ignored[childRepoRel] {
			continue
		}
		seen[name] = true

		e := listEntry{Name: name, isDir: d.IsDir()}
		if d.IsDir() {
			e.Name = name + "/"
		}

		var st Entry
		var has bool
		if status != nil && childRepoRel != "" {
			if d.IsDir() {
				has = status.IsTouched(childRepoRel)
			} else {
				st, has = status.Changed[childRepoRel]
			}
		}
		if changedOnly && !has {
			continue
		}
		if has && !d.IsDir() {
			e.Badge, e.BadgeKind, e.BadgeLabel = badgeFor(st)
		}

		e.URL = s.href(childRel, nil)
		if fi, err := d.Info(); err == nil && !d.IsDir() {
			e.Size = humanSize(fi.Size())
		}
		entries = append(entries, e)
	}

	// Deleted files still belong in the listing of the directory they lived in.
	if status != nil {
		for p, st := range status.Changed {
			if !st.Deleted() || path.Dir(p) != cmpDir(dirRepoRel) || seen[path.Base(p)] {
				continue
			}
			name := path.Base(p)
			childRel := path.Join(rel, name)
			if rel == "." {
				childRel = name
			}
			code, kind, label := badgeFor(st)
			entries = append(entries, listEntry{
				Name: name, Gone: true,
				Badge: code, BadgeKind: kind, BadgeLabel: label,
				URL: s.href(childRel, url.Values{"view": {"diff"}}),
			})
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].isDir != entries[j].isDir {
			return entries[i].isDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	data := listData{Entries: entries}
	if len(entries) == 0 {
		data.Empty = "Nothing here."
		if changedOnly {
			data.Empty = "No changes in this directory."
		}
	}
	if !changedOnly {
		data.Readme = s.readme(rel)
	}

	body, err := s.exec("listing.html", data)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	crumbs, leaf := s.crumbsFor(rel)
	s.render(w, r, page{
		Title:       leaf + "/",
		Crumbs:      crumbs,
		Leaf:        leaf + "/",
		Git:         s.repo != nil,
		ChangedOnly: changedOnly,
		ToggleURL:   toggleURL(r, changedOnly),
		Body:        body,
		Tree:        s.buildTree(r, rel, changedOnly),
	})
}

// cmpDir normalises a repo-relative directory for comparison against
// path.Dir output, which yields "." at the top level.
func cmpDir(d string) string {
	if d == "" || d == "." {
		return "."
	}
	return d
}

func (s *Server) readme(dir string) template.HTML {
	for _, name := range []string{"README.md", "readme.md", "Readme.md", "index.md"} {
		p := path.Join(dir, name)
		if dir == "." {
			p = name
		}
		b, err := s.readFile(p)
		if err != nil {
			continue
		}
		if html, err := s.rend.Markdown(b); err == nil {
			return html
		}
	}
	return ""
}

func (s *Server) exec(name string, data any) (template.HTML, error) {
	var sb strings.Builder
	if err := s.tpl.ExecuteTemplate(&sb, name, data); err != nil {
		return "", err
	}
	return template.HTML(sb.String()), nil
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for n/div >= unit && exp < 3 {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMG"[exp])
}

func toggleURL(r *http.Request, on bool) string {
	q := r.URL.Query()
	if on {
		q.Set("changed", "0")
	} else {
		q.Set("changed", "1")
	}
	u := url.URL{Path: r.URL.Path, RawQuery: q.Encode()}
	return u.String()
}
