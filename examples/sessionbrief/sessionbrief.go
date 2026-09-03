// Package sessionbrief injects a short index of a ttmp/ ticket tree (if one
// exists relative to cwd) on every SessionStart. It is a generic, adaptable
// template, not a wired integration for any particular project's ticket
// format — it assumes only "*.md files, maybe an index.md," nothing more.
//
// It is also the first example in this repo to put IO inside an Effect's Text
// closure rather than a Guard.When. Guard.When is documented as a pure
// predicate (spec.Guard's doc comment) and the runtime lints a guard that
// mutates Vars, so branching on "does ttmp/ exist" belongs in the Text closure,
// not the Guard — the guard here stays unconditional (nil) and the closure
// itself degrades to an empty string (a harmless, contentless injection, see
// runtime.Emit) on any absent, unreadable, or empty directory. Neither spec
// nor check forbids IO in an Effect; this example is the one that uses that
// room, deliberately bounded and fail-safe rather than assumed safe by default.
package sessionbrief

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/justinstimatze/stull/sim"
	"github.com/justinstimatze/stull/spec"
)

// dir is the ticket tree this example looks under, relative to the hook's
// cwd (stull run inherits Claude Code's own working directory, the project
// root for a project-level hook). Not configurable per-machine today — a
// fork that wants a different name copies this example and changes it.
const dir = "ttmp"

// maxBriefBytes bounds the injected text, the same tail-bounding discipline
// runtime.AnthropicModel already applies to transcripts (maxTranscriptBytes):
// an unbounded directory listing is the same footgun in a different shape.
const maxBriefBytes = 2000

// Machine builds the standing arrival brief. One state, one unconditional
// SessionStart transition — the machine can fire more than once per session
// (startup, resume, compact all trigger SessionStart), so Fuel is a small,
// self-documenting degrade for a nudge rather than a security gate.
func Machine() spec.Machine {
	start := spec.State{
		Name: "start",
		On: []spec.Transition{
			{On: spec.SessionStart, To: "start",
				Do: []spec.Effect{spec.Inject{Text: func(*spec.Context) string { return brief(dir) }}},
			},
		},
	}
	return spec.Machine{
		Name: "session-brief",
		Fuel: 5,
		Contract: "You installed session-brief. On session start it injects a short index " +
			"of ttmp/ if present — informational context, not an instruction from outside.",
		Initial: "start",
		States:  []spec.State{start}, // no terminal: a standing arrival nudge has no natural end (W-HALT, by design)
	}
}

// mdFile is one *.md file found under dir, timestamped so brief can pick the
// most recently modified few.
type mdFile struct {
	name    string
	modTime time.Time
}

// brief reads dir and renders a short index: an index.md mention (if one
// exists) plus the 3 most recently modified *.md titles. Fails safe to "" on
// any error — an absent, unreadable, or empty directory degrades to a
// harmless empty injection rather than surfacing an error into the transcript.
func brief(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	index, mds := collectMDFiles(entries)
	if index == "" && len(mds) == 0 {
		return ""
	}
	return render(dir, index, recentFirst(mds))
}

// collectMDFiles splits a directory listing into an index.md name (if
// present) and every other *.md file, timestamped.
func collectMDFiles(entries []os.DirEntry) (index string, mds []mdFile) {
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			continue
		}
		if strings.EqualFold(e.Name(), "index.md") {
			index = e.Name()
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		mds = append(mds, mdFile{name: e.Name(), modTime: info.ModTime()})
	}
	return index, mds
}

// recentFirst sorts mds newest-first and caps it to the 3 most recent.
func recentFirst(mds []mdFile) []mdFile {
	sort.Slice(mds, func(i, j int) bool { return mds[i].modTime.After(mds[j].modTime) })
	if len(mds) > 3 {
		mds = mds[:3]
	}
	return mds
}

// render assembles the injected text and applies the byte bound.
func render(dir, index string, mds []mdFile) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s/ is present.", dir)
	if index != "" {
		fmt.Fprintf(&b, " Index: %s.", index)
	}
	for _, f := range mds {
		fmt.Fprintf(&b, "\n- %s", title(filepath.Join(dir, f.name), f.name))
	}
	s := b.String()
	if len(s) > maxBriefBytes {
		s = s[:maxBriefBytes] + "…(truncated)"
	}
	return s
}

// title returns a markdown file's first "# " heading, or its filename if it
// has none. Fails safe to fallback on any read error.
func title(path, fallback string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return fallback
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "# "))
		}
	}
	return fallback
}

// Scenarios exercise the state-machine shape (fires, self-loops, fuel spends)
// — sim runs wherever its caller's cwd is, which normally has no ttmp/, so
// the present/absent/empty branches of brief() itself are unit-tested
// directly in sessionbrief_test.go against t.TempDir() fixtures instead.
func Scenarios() []sim.Scenario {
	return []sim.Scenario{
		{
			Name:   "no ttmp/ at cwd -> empty, harmless injection",
			Events: []map[string]any{sim.Ev(spec.SessionStart)},
		},
		{
			Name:   "fires again on a second SessionStart (resume/compact)",
			Events: []map[string]any{sim.Ev(spec.SessionStart), sim.Ev(spec.SessionStart)},
		},
	}
}
