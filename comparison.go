package main

import (
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const reviewPrefix = assetPrefix + "/review/"

var objectID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// A comparison is immutable and shared across requests. Only metadata is
// retained; blobs are fetched by object ID when a file is opened.
type comparison struct {
	base, target, prefix string
	baseLabel            string
	status               *Status
	files                map[string]revisionEntry
	dirs                 map[string][]fs.DirEntry
	deleted              map[string][]string // serve-relative directory -> repo-relative paths
}

type revisionEntry struct {
	name, blob string
	size       int64
}

func (e revisionEntry) Name() string      { return e.name }
func (e revisionEntry) Size() int64       { return e.size }
func (e revisionEntry) IsDir() bool       { return e.blob == "" }
func (e revisionEntry) Mode() fs.FileMode { return e.Type() | 0444 }
func (e revisionEntry) Type() fs.FileMode {
	if e.IsDir() {
		return fs.ModeDir
	}
	return 0
}
func (e revisionEntry) ModTime() time.Time         { return time.Time{} }
func (e revisionEntry) Sys() any                   { return nil }
func (e revisionEntry) Info() (fs.FileInfo, error) { return e, nil }

func (c *comparison) add(rel string, e revisionEntry) {
	if _, ok := c.files[rel]; ok {
		return
	}
	c.files[rel] = e
	if rel == "." {
		return
	}
	d := path.Dir(rel)
	c.add(d, revisionEntry{name: path.Base(d)})
	c.dirs[d] = append(c.dirs[d], e)
}

func (s *Server) status() *Status {
	if s.review != nil {
		return s.review.status
	}
	return s.repo.Status()
}

func (s *Server) stat(rel string) (fs.FileInfo, error) {
	if s.review == nil {
		return s.fsRoot.Stat(rel)
	}
	if e, ok := s.review.files[rel]; ok {
		return e, nil
	}
	return nil, fs.ErrNotExist
}

func (s *Server) readDir(rel string) ([]fs.DirEntry, error) {
	if s.review == nil {
		return fs.ReadDir(s.fsRoot.FS(), rel)
	}
	return s.review.dirs[rel], nil
}

func (s *Server) readFile(rel string) ([]byte, error) {
	if s.review == nil {
		return s.fsRoot.ReadFile(rel)
	}
	id := s.review.files[rel].blob
	if id == "" {
		return nil, fs.ErrNotExist
	}
	return s.repo.run("cat-file", "blob", id)
}

func (s *Server) loadComparison(base, target string) (*comparison, error) {
	key := base + "/" + target
	if c, ok := s.reviews.get(key); ok {
		return c, nil
	}
	root := s.repoRel(".")
	if root == "" {
		return nil, fs.ErrNotExist
	}
	// Direct links must identify commit snapshots, not arbitrary subtrees.
	baseLabel := base[:8]
	for i, id := range []string{base, target} {
		typ, err := s.repo.run("cat-file", "-t", id)
		if err == nil && string(typ) == "commit\n" {
			continue
		}
		if i == 0 {
			if empty, err := s.repo.emptyTree(); err == nil && id == empty {
				baseLabel = "empty tree"
				continue
			}
		}
		return nil, fs.ErrNotExist
	}
	c := &comparison{
		base: base, target: target, prefix: reviewPrefix + key,
		baseLabel: baseLabel,
		status:    &Status{Changed: map[string]Entry{}, Touched: map[string]bool{}},
		files:     map[string]revisionEntry{},
		dirs:      map[string][]fs.DirEntry{},
		deleted:   map[string][]string{},
	}
	c.add(".", revisionEntry{name: "."})
	// Literal pathspecs keep both sides of rename detection under -root.
	out, err := s.repo.run("--literal-pathspecs", "diff", "--name-status", "-z", "-M", base, target, "--", root)
	if err != nil {
		return nil, err
	}
	fields := strings.Split(string(out), "\x00")
	for len(fields) >= 3 {
		code, p := fields[0], fields[1]
		fields = fields[2:]
		e := Entry{Y: code[0]}
		if code[0] == 'R' || code[0] == 'C' {
			e.Orig, p = p, fields[0]
			fields = fields[1:]
		}
		c.status.Changed[p] = e
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			c.status.Touched[d] = true
		}
	}
	out, err = s.repo.run("--literal-pathspecs", "ls-tree", "-rlz", target, "--", root)
	if err != nil {
		return nil, err
	}
	// Avoid resolving the filesystem root once per file on large trees.
	prefix := ""
	if root != "." {
		prefix = root + "/"
	}
	for rec := range strings.SplitSeq(string(out), "\x00") {
		meta, p, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		parts := strings.Fields(meta)
		rel, ok := strings.CutPrefix(p, prefix)
		if !ok || len(parts) != 4 || parts[1] != "blob" || !fs.ValidPath(rel) {
			continue
		}
		size, err := strconv.ParseInt(parts[3], 10, 64)
		if err != nil {
			return nil, err
		}
		c.add(rel, revisionEntry{name: path.Base(rel), blob: parts[2], size: size})
	}
	// Retain parents even when the last file in a directory was removed.
	for p, e := range c.status.Changed {
		if rel, ok := strings.CutPrefix(p, prefix); ok && e.Deleted() {
			d := path.Dir(rel)
			c.add(d, revisionEntry{name: path.Base(d)})
			c.deleted[d] = append(c.deleted[d], p)
		}
	}
	s.reviews.put(key, c)
	return c, nil
}

func (r *Repo) resolveCommit(ref string) (string, error) {
	out, err := r.run("rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	id := strings.TrimSpace(string(out))
	if err != nil || !objectID.MatchString(id) {
		return "", fmt.Errorf("unknown commit: %s", ref)
	}
	return id, nil
}

// firstParent uses the empty tree for the initial commit, without creating
// any objects in the repository.
func (r *Repo) firstParent(target string) (string, error) {
	out, err := r.run("rev-list", "--parents", "-1", target)
	if err != nil {
		return "", err
	}
	if ids := strings.Fields(string(out)); len(ids) > 1 {
		return ids[1], nil
	}
	return r.emptyTree()
}

func (r *Repo) emptyTree() (string, error) {
	out, err := r.run("hash-object", "-t", "tree", "--stdin")
	return strings.TrimSpace(string(out)), err
}

type recentCommit struct{ ID, Short, Subject, Date string }
type pickerData struct {
	Base, Target, Error string
	Recent              []recentCommit
}

func (s *Server) serveCompare(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	data := pickerData{Base: q.Get("base"), Target: q.Get("target")}
	if data.Target == "" {
		data.Target = "HEAD"
	}
	if q.Has("base") || q.Has("commit") {
		if q.Has("commit") {
			data.Target = q.Get("commit")
			data.Base = data.Target + "^"
		}
		target, err := s.repo.resolveCommit(data.Target)
		var base string
		if err == nil {
			if q.Has("commit") {
				base, err = s.repo.firstParent(target)
			} else {
				base, err = s.repo.resolveCommit(data.Base)
			}
		}
		if err == nil {
			http.Redirect(w, r, reviewPrefix+base+"/"+target+"/", http.StatusFound)
			return
		}
		data.Error = err.Error()
	} else {
		data.Base = "HEAD~1"
	}
	out, _ := s.repo.run("--literal-pathspecs", "log", "-30", "--format=%H%x09%h%x09%as%x09%s", "--", s.repoRel("."))
	for line := range strings.SplitSeq(string(out), "\n") {
		f := strings.SplitN(line, "\t", 4)
		if len(f) == 4 {
			data.Recent = append(data.Recent, recentCommit{f[0], f[1], f[3], f[2]})
		}
	}
	body, err := s.exec("compare.html", data)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	s.render(w, r, page{Title: "Compare revisions", Leaf: "Compare revisions", Crumbs: []crumb{{"Working tree", "/"}}, Body: body, Tree: s.buildTree(r, ".", false)})
}
