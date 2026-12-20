package main

import (
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func reviewRequest(t *testing.T, s *Server, url string, code int) string {
	t.Helper()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
	if w.Code != code {
		t.Fatalf("GET %s: got %d, want %d: %.300s", url, w.Code, code, w.Body.String())
	}
	if code == 302 {
		return w.Header().Get("Location")
	}
	return w.Body.String()
}

func reviewGit(t *testing.T, s *Server) func(...string) string {
	return func(args ...string) string {
		t.Helper()
		out, err := s.repo.run(args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
}

func TestComparison(t *testing.T) {
	s := newTestRepo(t, ".")
	git := reviewGit(t, s)
	git("rm", "-q", "docs/guide.md")
	git("mv", "src/api/router.go", "src/api/routes.go")
	write(t, filepath.Join(s.root, "README.md"), "# committed\n")
	git("add", "-A")
	git("commit", "-qm", "update files")
	write(t, filepath.Join(s.root, "README.md"), "# worktree\n")
	get := func(u string) string { return reviewRequest(t, s, u, 200) }
	if !strings.Contains(get("/__rsrv/compare"), "update files") {
		t.Fatal("missing recent commit")
	}
	root := reviewRequest(t, s, "/__rsrv/compare?base=HEAD~1&target=HEAD", 302)
	if root != reviewRequest(t, s, "/__rsrv/compare?commit=HEAD", 302) {
		t.Fatal("single commit comparison differs")
	}
	listing := get(root + "?changed=1")
	for _, want := range []string{"docs/guide.md", "src/api/routes.go", "src/core/new.go", root + "README.md", `data-every="0"`} {
		if !strings.Contains(listing, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(listing, "engine.go") {
		t.Error("unchanged file visible")
	}
	for _, tc := range []struct{ url, want string }{
		{"README.md", "committed"}, {"README.md", "root"}, {"README.md?view=rendered", "committed"},
		{"docs/guide.md", "(deleted)"}, {"src/api/routes.go", "src/api/router.go"},
		{"__rsrv/tree?path=src/api", root + "src/api/routes.go"},
	} {
		if body := get(root + tc.url); !strings.Contains(body, tc.want) || strings.Contains(body, "worktree") {
			t.Errorf("%s: expected %q and no live content", tc.url, tc.want)
		}
	}
	write(t, filepath.Join(s.root, "src/core/new.go"), "package live\n")
	git("commit", "-qam", "advance HEAD")
	if got := get(root + "src/core/new.go?view=raw"); got != "package core\n" {
		t.Errorf("pinned raw: %q", got)
	}
	if got := get("/src/core/new.go?view=raw"); got != "package live\n" {
		t.Errorf("live raw: %q", got)
	}
	s.maxDiffLines = 1
	if got := get(root + "README.md"); !strings.Contains(got, "unified diff") || strings.Contains(got, "worktree") {
		t.Error("wrong unified fallback")
	}
	s.maxDiffLines = 0
	if got := get(root + "docs/guide.md"); !strings.Contains(got, "unified diff") || strings.Contains(got, "?view=source") {
		t.Error("deleted file should offer only the diff")
	}
}

func TestReviewMerge(t *testing.T) {
	s := newTestRepo(t, ".")
	git := reviewGit(t, s)
	git("tag", "baseline")
	git("add", "-A")
	git("commit", "-qm", "topic changes")
	git("branch", "topic")
	merge := git("commit-tree", "HEAD^{tree}", "-p", "baseline", "-p", "topic", "-m", "merge topic")
	root := reviewRequest(t, s, "/__rsrv/compare?commit="+merge, 302)
	if root != reviewRequest(t, s, "/__rsrv/compare?base=baseline&target="+merge, 302) {
		t.Fatal("merge review did not use first parent")
	}
	branch := reviewRequest(t, s, "/__rsrv/compare?base=baseline&target=topic", 302)
	if !strings.Contains(reviewRequest(t, s, branch, 200), "new.go") {
		t.Fatal("missing changes between tag and branch")
	}
}

func TestReviewBinaryAndLargeBlob(t *testing.T) {
	s := newTestRepo(t, ".")
	git := reviewGit(t, s)
	write(t, filepath.Join(s.root, "binary.dat"), "a\x00b")
	large := strings.Repeat("x", maxTextBytes+1)
	write(t, filepath.Join(s.root, "large.bin"), large)
	git("add", "-A")
	git("commit", "-qm", "add binary files")
	root := reviewRequest(t, s, "/__rsrv/compare?commit=HEAD", 302)
	if !strings.Contains(reviewRequest(t, s, root+"binary.dat", 200), "Binary file") {
		t.Fatal("missing binary notice")
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("HEAD", root+"large.bin", nil))
	if w.Body.Len() != 0 || w.Header().Get("Content-Length") != strconv.Itoa(len(large)) {
		t.Fatal("incorrect HEAD response")
	}
	if reviewRequest(t, s, root+"large.bin", 200) != large {
		t.Error("incorrect large blob")
	}
}

func TestComparisonSubtree(t *testing.T) {
	s := newTestRepo(t, "src")
	root := reviewRequest(t, s, "/__rsrv/compare?commit=HEAD", 302)
	body := reviewRequest(t, s, root+"?changed=1", 200)
	if !strings.Contains(body, "handler.go") || strings.Contains(body, "README.md") || strings.Contains(body, "new.go") {
		t.Fatal("incorrect historical subtree")
	}
	reviewRequest(t, s, root+"README.md", 404)
	reviewRequest(t, s, root+"core/new.go", 404)
	if body := reviewRequest(t, s, root+"api/handler.go", 200); !strings.Contains(body, `class="diff chroma"`) {
		t.Fatal("root commit has no diff")
	}
	if body := reviewRequest(t, s, "/__rsrv/compare?base=--help", 200); !strings.Contains(body, "unknown commit") {
		t.Fatal("invalid revision not reported")
	}
}
