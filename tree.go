package main

import (
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
)

// maxTreeDepth guards against a pathological symlink-free but very deep tree,
// and against a cookie asking for more expansion than is reasonable.
const maxTreeDepth = 32

// openCookie is the set of directories the reader has expanded by hand. It is
// kept in a cookie rather than localStorage so the server can render the tree
// already expanded, instead of the page loading collapsed and then popping open
// once JavaScript catches up.
const openCookieName = "rsrv_open"

type treeNode struct {
	Name       string
	Rel        string
	URL        string
	IsDir      bool
	Open       bool
	Current    bool
	Badge      string
	BadgeKind  string
	BadgeLabel string
	Children   []treeNode
}

func parseOpenCookie(r *http.Request) map[string]bool {
	out := map[string]bool{}
	c, err := r.Cookie(openCookieName)
	if err != nil {
		return out
	}
	raw, err := url.QueryUnescape(c.Value)
	if err != nil {
		return out
	}
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out[p] = true
		}
	}
	return out
}

// serveRelFromRepoRel converts a repository-relative path to one relative to
// the serve root, which differ whenever -root points below the repository top
// level. Paths outside the serve root are dropped.
func (s *Server) serveRelFromRepoRel(p string) (string, bool) {
	rootRepoRel := s.repoRel(".")
	if rootRepoRel == "" {
		return "", false
	}
	if rootRepoRel == "." {
		return p, true
	}
	if p == rootRepoRel {
		return ".", true
	}
	if strings.HasPrefix(p, rootRepoRel+"/") {
		return strings.TrimPrefix(p, rootRepoRel+"/"), true
	}
	return "", false
}

// expandSet is every directory whose children should be rendered: the ancestors
// of whatever is on screen (so the tree always shows where you are), whatever
// the reader has expanded, and — when the changed filter is on — every
// directory containing a change, so the filtered tree opens straight onto the
// files that differ.
func (s *Server) expandSet(currentRel string, changedOnly bool, open map[string]bool) map[string]bool {
	expand := map[string]bool{".": true}
	for k := range open {
		expand[k] = true
	}
	if currentRel != "." && currentRel != "" {
		if fi, err := s.stat(currentRel); err == nil && fi.IsDir() {
			expand[currentRel] = true
		}
		for d := path.Dir(currentRel); d != "." && d != "/" && d != ""; d = path.Dir(d) {
			expand[d] = true
		}
	}
	if changedOnly && s.repo != nil {
		for d := range s.status().Touched {
			if rel, ok := s.serveRelFromRepoRel(d); ok {
				expand[rel] = true
			}
		}
	}
	return expand
}

// treeChildren renders one directory level, recursing into whichever children
// the expand set names.
func (s *Server) treeChildren(dir, currentRel string, changedOnly bool, expand map[string]bool, depth int) []treeNode {
	if depth > maxTreeDepth {
		return nil
	}
	dirents, err := s.readDir(dir)
	if err != nil {
		return nil
	}

	dirRepoRel := s.repoRel(dir)
	var status *Status
	if s.repo != nil {
		status = s.status()
	}

	ignored := s.ignoredIn(dirRepoRel, dirents)

	nodes := make([]treeNode, 0, len(dirents))
	for _, d := range dirents {
		name := d.Name()
		if name == ".git" {
			continue
		}
		childRel := name
		if dir != "." {
			childRel = path.Join(dir, name)
		}
		childRepoRel := ""
		if dirRepoRel != "" {
			childRepoRel = path.Join(dirRepoRel, name)
		}
		if ignored[childRepoRel] {
			continue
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

		n := treeNode{
			Name:    name,
			Rel:     childRel,
			URL:     s.href(childRel, nil),
			IsDir:   d.IsDir(),
			Current: childRel == currentRel,
		}
		if has && !d.IsDir() {
			n.Badge, n.BadgeKind, n.BadgeLabel = badgeFor(st)
		}
		if d.IsDir() && expand[childRel] {
			n.Open = true
			n.Children = s.treeChildren(childRel, currentRel, changedOnly, expand, depth+1)
		}
		nodes = append(nodes, n)
	}

	if s.review != nil {
		for _, p := range s.review.deleted[dir] {
			e := status.Changed[p]
			rel := path.Join(dir, path.Base(p))
			if _, exists := s.review.files[rel]; exists {
				continue
			}
			n := treeNode{Name: path.Base(p), Rel: rel, Current: rel == currentRel, URL: s.href(rel, nil)}
			n.Badge, n.BadgeKind, n.BadgeLabel = badgeFor(e)
			nodes = append(nodes, n)
		}
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].IsDir != nodes[j].IsDir {
			return nodes[i].IsDir
		}
		return strings.ToLower(nodes[i].Name) < strings.ToLower(nodes[j].Name)
	})
	return nodes
}

func (s *Server) buildTree(r *http.Request, currentRel string, changedOnly bool) []treeNode {
	expand := s.expandSet(currentRel, changedOnly, parseOpenCookie(r))
	return s.treeChildren(".", currentRel, changedOnly, expand, 0)
}

// serveTree returns one directory's children as an HTML fragment, for the
// sidebar to splice in when a directory is expanded.
func (s *Server) serveTree(w http.ResponseWriter, r *http.Request) {
	dir := path.Clean("/" + r.URL.Query().Get("path"))
	dir = strings.TrimPrefix(dir, "/")
	if dir == "" {
		dir = "."
	}
	fi, err := s.stat(dir)
	if err != nil || !fi.IsDir() {
		http.Error(w, "not a directory", http.StatusNotFound)
		return
	}

	changedOnly := s.changedOnly(w, r)

	// The client passes the path it is displaying so that a directory expanded
	// after page load still marks the current file.
	current := strings.TrimPrefix(path.Clean("/"+r.URL.Query().Get("current")), "/")
	if current == "" {
		current = "."
	}

	expand := s.expandSet(dir, changedOnly, parseOpenCookie(r))
	nodes := s.treeChildren(dir, current, changedOnly, expand, 0)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	if err := s.tpl.ExecuteTemplate(w, "treelist", nodes); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}
