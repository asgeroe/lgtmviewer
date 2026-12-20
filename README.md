# lgtm viewer

A read-only web viewer for a directory on a remote machine. Serves rendered
markdown and HTML, syntax-highlighted source for everything else, and a
side-by-side diff of the working tree against `HEAD` or between two commits.

Built as a single static binary, so it drops onto a dev VM with `scp` and no
runtime to install.

## Usage

```
go install github.com/asgeroe/lgtmviewer@latest
lgtmviewer
```

That puts the binary in `$(go env GOPATH)/bin` (or `$GOBIN`). Requires Go
1.26.2 or later; newer Go versions download it automatically.

From a checkout, `make install` builds and copies the binary to
`~/.local/bin` instead. `make` alone just builds `./lgtmviewer`. Install elsewhere with
`make install PREFIX=/usr/local` (may need `sudo`); `make uninstall` takes the
same `PREFIX`. `make test` runs the tests and `make clean` removes the binary.

| Flag | Default | Meaning |
|---|---|---|
| `-root` | `.` | Directory to serve |
| `-addr` | `:8081` | Listen address |
| `-theme` | `github` | Default chroma style for light mode |
| `-dark-theme` | `github-dark` | Default chroma style for dark mode |
| `-max-diff-lines` | `12000` | Combined old+new line count above which the side-by-side view falls back to a unified diff |
| `-refresh` | `2s` | How often an open page checks for changes on disk; `0` turns checking off |

## Appearance

The `◐` button in the header opens a picker: a light/dark/auto mode switch and a
dropdown for each of the two syntax styles, grouped by the background they were
designed for. All 74 chroma styles are available. `-theme` and `-dark-theme` set
the starting point; the picker overrides them.

Switching is instant and needs no reload, because chroma is asked for
class-based output (`<span class="k">`, not `<span style="color:…">`). The
rendered HTML is then byte-identical for every style — verified across several
— so a theme change is only a stylesheet swap. Nothing is re-lexed and the
render cache stays valid.

`/__rsrv/syntax.css?l=<light>&d=<dark>` generates that stylesheet, writing each
palette twice — once for an explicit choice and once for the matching system
preference:

```
:root[data-theme="light"] …                                    light, forced
@media (prefers-color-scheme: light) { :root:not([data-theme="dark"]) … }
:root[data-theme="dark"] …                                     dark, forced
@media (prefers-color-scheme: dark)  { :root:not([data-theme="light"]) … }
```

Both palettes must be scoped, and this is not obvious. Leaving the light rules
unscoped as a base layer works fine for a matched pair like
`github`/`github-dark`, but styles do not cover the same token types: any type
the dark style leaves undefined keeps the light style's colour, which on a dark
background is invisible text. Paired with `github`, 37 of the 38 dark styles
have such a gap — `dracula` misses `nx` and `p`, which in Go is most of a file.
Scoping both palettes means an undefined token falls through to the active
style's own default text colour instead. Results are cached per pair.

The choice lives in a cookie, so the server names the right stylesheet and sets
`data-theme` in the first response: no flash of the wrong theme on load. Style
names from that cookie are checked against the known set before being used —
`styles.Get` returns a *fallback* rather than `nil` for an unknown name, so a
nil check alone would pass anything straight into a URL.

The code surface — the source view, markdown code blocks, and the diff table —
takes its background from the syntax style, so foreground and background always
come from the same palette and are readable together by construction. Diff row
tints are `rgba`, so they compose over whatever that background turns out to be.

One deliberate limit: the page chrome (header, sidebar, listings) has its own
two palettes and does not follow the syntax style. Picking dracula gives you
dracula code on a neutral dark UI, the way an editor theme and a UI theme are
usually separate.

A few styles make low-contrast choices of their own — `vim` puts navy comments
on black, for instance. That is the style as its author wrote it, and is left
alone.

## Views

Each file gets a tab strip. Which tabs appear depends on the file:

- **rendered** — markdown through goldmark (GFM tables, task lists, footnotes,
  autolinks), with fenced code blocks highlighted by the same lexers used
  everywhere else.
- **raw** — the bytes, served with their real content type. HTML files default
  to this, so relative assets and scripts still resolve.
- **source** — syntax-highlighted, with linkable line numbers: `file.go#L42`.
- **diff** — side by side, offered when the file differs from the selected base.

Picking **diff** is sticky: move to another file through the tree, a listing or
a breadcrumb — none of which carry a view — and you stay on the diff instead of
dropping back to that file's default. Files with nothing to diff fall back to
their normal view and show a greyed-out `diff` tab, so it stays obvious the mode
is still on. Clicking any other tab turns it off.

Only diff is sticky. It is a mode you are in for as long as you are reviewing,
whereas rendered and source are per-file choices, and carrying `raw` from one
file to the next would be actively unhelpful.

Directories list their contents and render `README.md` (or `index.md`) below the
listing. Paths git ignores are hidden, which keeps `node_modules` and friends
out of the way.

## Reviewing commits

Open **Compare** in the header. Select a recent commit to see what it changed
relative to its first parent (or the empty tree for the initial commit). Select
**Compare to HEAD** beside a commit to see everything that changed *since* it.
For any other pair, enter commit hashes, branches, tags or expressions like
`HEAD~3` in **From** and **To**. This compares the two snapshots directly,
not their merge base.

The review opens with **changed only** enabled by default. Changed text files
open in diff view; source, rendered and raw views show the **To** revision.
Turn off the filter to browse the rest of that snapshot. The filter preference
is separate from the working tree's. **Working tree** returns to the live view.

Review URLs pin both object IDs, so you can bookmark a review or open several
in different tabs. No checkout is needed and the review does not auto-refresh.
Anyone with access to the viewer can read historical versions under `-root`,
including files that have since been deleted.

## Sidebar

An expandable file tree sits on the left; `☰` in the header collapses it, and
that choice persists. The ancestors of whatever you are looking at are always
expanded, so the tree opens showing where you are, with the current file
highlighted.

Directories you expand by hand are remembered in a cookie rather than in
`localStorage`. That is deliberate: the server can then render the tree already
expanded on the next navigation, instead of the page arriving collapsed and
unfolding a moment later once the script runs. Expanding a directory for the
first time fetches just that level from `/__rsrv/tree`, so opening the sidebar
on a large repository does not mean walking it.

With the changed filter on, the tree prunes to changed paths and expands every
directory containing one — the whole set of edits is visible at once without
clicking. On a 2000-file repository with 18 changes that renders 43 nodes in
about 40ms cold, 2ms warm.

Without JavaScript the tree still renders and every name is a link; only
click-to-expand and the collapse toggle stop working.

## The changed filter

`changed only` in the header restricts every listing to paths that differ from
the last commit. A directory survives the filter if anything beneath it changed,
so you can walk down to the edits without guessing. The setting is a cookie, so
it holds while you navigate.

Files deleted from the working tree still appear, greyed out, linking to a diff
of what was removed.

## Refresh

`⟳` in the header reloads the page. Beside it, `auto` makes the page reload by
itself whenever something it shows changes on disk. With auto off, `⟳` lights
up instead and you reload when you are ready, which is kinder mid-read. The
choice persists.

There is no file watcher. Each page is rendered with a fingerprint of what it
shows — the git status snapshot, plus the file's size and mtime, or for a
directory those of every file it lists — and polls `/__rsrv/stamp` for the
current one. A poll is a stat and the same one-second-cached `git status` pages
already use: about 7ms on a 1,300-file repository, so a visible tab every two
seconds costs well under 1% of a core. Polling pauses while the tab is hidden and
catches up when it is shown, stops altogether once the page knows it is stale,
and backs off to 30s if the server goes away. `-refresh 0` turns it off and
leaves only the button.

- The page is fingerprinted *before* its content is read, so an edit landing
  mid-render — a cold diff of a large file takes seconds — leaves the page stale
  by its own stamp rather than missed.
- The file's mtime is needed as well as the status: editing a file that is
  already modified does not change `git status`.
- A directory's fingerprint leaves out ignored entries and subdirectory mtimes.
  Neither is on screen, and a log file being written would otherwise reload the
  listing on every poll.
- Auto reload waits while text is selected or the theme picker is open.

One gap: HEAD moving underneath a file that stays modified, with nothing else
in the status changing, is not noticed until something else does.

## Side-by-side diff

The whole file is shown on both sides, not just changed hunks — unchanged lines
keep their line numbers on each side and only the tint marks what moved.
Adjacent deletions and insertions are zipped into rows so a changed line sits
directly opposite its replacement, with filler padding whichever side is
shorter.

### Minimap

A strip down the right edge maps the whole file: one tick per run of changed
lines, coloured by kind, with a box showing the current viewport. Click or drag
it to move. The header also gets `↑ 3 / 17 ↓` — buttons and a counter for
stepping between changes, bound to `n`/`p` (or `j`/`k`).

Ticks are placed from measured row geometry rather than line counts, so a
soft-wrapped line occupies its true height and the marks stay in register with
what you actually scroll past.

The default comparison is **working tree vs `HEAD`**, which is why it uses
`git diff HEAD` rather than plain `git diff`: staged changes are still
differences from the last commit, and would otherwise vanish from the view.

Highlighting is done by lexing each version once and then splitting the token
stream on line boundaries. Chroma's own HTML output cannot be cut into rows —
a single token (a block comment, a raw string) may span many lines — so the
split has to happen before formatting.

## Implementation notes

- **Path containment** uses `os.Root`, so symlinks pointing outside `-root`
  fail to resolve rather than being followed.
- **`git status` is cached** for one second. A markdown page pulling in a dozen
  images would otherwise fan out into a dozen subprocesses.
- **Highlighted output is cached** by content hash, 32 files per cache. The
  `HEAD` side of a diff does not change while you edit, so re-reads are cheap:
  roughly 2.2s cold and 0.14s warm for a 15k-line Go file.
- **The sidebar, minimap, theme picker and refresh poll are the only
  JavaScript** — one file, no build step, no dependencies. Everything else is
  server-rendered.
- **The line diff is Myers**, with common prefixes and suffixes trimmed first
  and the search depth bounded — the trace is O(D²), so a file rewritten end to
  end would otherwise be pathological. Past the bound the region is reported as
  wholly replaced.

## Not included

No editing, search or intra-line highlighting. The live working tree is always
compared against `HEAD`.
