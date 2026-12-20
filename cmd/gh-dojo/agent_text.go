package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Trum-ok/gh-dojo/internal/agent"
	"github.com/Trum-ok/gh-dojo/internal/config"
	"github.com/Trum-ok/gh-dojo/internal/issue"
	"github.com/Trum-ok/gh-dojo/internal/render"
	"github.com/Trum-ok/gh-dojo/internal/workflow"
	"github.com/spf13/cobra"
)

// agentDoc is what agent install writes: this project's process as
// instructions for an agent, in English, built from the config (through
// describeProcess, so it says what describe says), followed by the
// project's [agent] notes as they are. It depends only on the config, the
// notes and this build's commands, never on the directory it runs in.
type agentDoc struct {
	cfg *config.Config
	// p is describe's process of cfg without what rules explains (the
	// blockers and sub-issues checks, the link, confirm, release), so a
	// verb's line does not say it twice.
	p     *describeResult
	cmds  []string // the built-in commands, for hasCommand
	notes string   // "" or markdown ending in a newline
}

// newAgentDoc collects the doc of cfg. root gives the commands this build
// has, so a command added later (next, release) shows up without a list
// to keep here.
func newAgentDoc(cfg *config.Config, root *cobra.Command, notes string) *agentDoc {
	plain := *cfg
	plain.Verbs = slices.Clone(cfg.Verbs)
	for i := range plain.Verbs {
		plain.Verbs[i].Blockers, plain.Verbs[i].Confirm, plain.Verbs[i].SubIssues = "", false, ""
	}
	d := &agentDoc{cfg: cfg, p: describeProcess(&plain), notes: notes}
	for i := range d.p.Verbs {
		d.p.Verbs[i].release = false
	}
	var walk func(c *cobra.Command, prefix string)
	walk = func(c *cobra.Command, prefix string) {
		for _, sub := range c.Commands() {
			if !sub.IsAvailableCommand() || sub.GroupID == verbsGroup.ID || sub.Name() == "help" {
				continue
			}
			if sub.HasAvailableSubCommands() {
				walk(sub, prefix+sub.Name()+" ")
				continue
			}
			d.cmds = append(d.cmds, prefix+sub.Name())
		}
	}
	walk(root, "")
	return d
}

// skill is shared by Claude Code and Codex: front matter, the generated marker, the
// instructions with a top-level heading, then the notes.
//
// Claude Code reads at most maxDescription characters of the description:
// a longer one, with [agent] description, is an error.
func (d *agentDoc) skill() (string, error) {
	desc := d.description()
	if n := render.RuneLen(desc); n > maxDescription {
		return "", render.Usage("%s: agent.description makes the skill's description %d characters, over %d",
			d.cfg.Display, n, maxDescription).WithFix("shorten description in [agent] of " + d.cfg.Display)
	}
	var b strings.Builder
	b.WriteString("---\nname: gh-dojo\ndescription: " + yamlString(desc) + "\n---\n\n")
	b.WriteString(agent.Generated(config.FileName, version) + "\n\n")
	b.WriteString(d.body(1))
	if d.notes != "" {
		b.WriteString("\n" + d.notes)
	}
	return b.String(), nil
}

// maxDescription is the longest skill description Claude Code takes.
const maxDescription = 1024

// section is the section of a shared file (AGENTS.md): the instructions one
// heading level down, then the notes; Prepare adds the markers.
func (d *agentDoc) section() string {
	s := d.body(2)
	if d.notes != "" {
		s += "\n" + d.notes
	}
	return s
}

// description tells an agent when to load the skill: whenever it deals
// with this project's issues; [agent] description adds to it.
func (d *agentDoc) description() string {
	whose := "this repository"
	if r := d.cfg.Board.Repos; len(r) > 0 {
		whose = strings.Join(r, " and ")
	}
	s := "Manage GitHub Projects issues for " + whose + " with gh dojo. Load when reading, creating, taking, commenting on, blocking, moving or finishing issues, or choosing what to work on next."
	if extra := d.cfg.Agent.Description; extra != "" {
		s += " " + extra
	}
	return s
}

// yamlString quotes s for YAML front matter: a JSON string is a valid
// double-quoted YAML scalar.
func yamlString(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // a string always encodes
	return strings.TrimSuffix(b.String(), "\n")
}

// mdWriter writes markdown blocks separated by blank lines; level is the
// level of the doc's own heading.
type mdWriter struct {
	b     strings.Builder
	level int
}

func (w *mdWriter) heading(depth int, text string) {
	w.block(strings.Repeat("#", w.level+depth) + " " + text)
}

func (w *mdWriter) block(text string) {
	if w.b.Len() > 0 {
		w.b.WriteString("\n")
	}
	w.b.WriteString(text + "\n")
}

func (w *mdWriter) para(format string, a ...any) { w.block(fmt.Sprintf(format, a...)) }

func (w *mdWriter) list(items []string) {
	if len(items) > 0 {
		w.block("- " + strings.Join(items, "\n- "))
	}
}

// code marks s as code: `s`.
func code(s string) string { return "`" + s + "`" }

// codeEach marks each of list as code.
func codeEach(list []string) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = code(s)
	}
	return out
}

// codes marks each of list as code and joins them with ", ".
func codes(list []string) string { return strings.Join(codeEach(list), ", ") }

// body is the generated instructions; level is the level of their heading.
func (d *agentDoc) body(level int) string {
	w := &mdWriter{level: level}
	cfg := d.cfg
	w.heading(0, "Issues and the board: gh dojo")

	where := "in the current repository"
	if len(cfg.Board.Repos) > 0 {
		where = "of " + strings.Join(cfg.Board.Repos, ", ")
	}
	preset := ""
	if cfg.Preset != "" {
		preset = " (preset " + code(cfg.Preset) + ")"
	}
	w.para("Issues %s use GitHub Projects board %s #%d and %s%s. Use **only** `gh dojo` to create, take, move, comment on or block issues. "+
		"Never bypass it with `gh project` or the API. Use `gh issue` only for required operations gh dojo lacks, such as editing titles or bodies.",
		where, cfg.Board.Owner, cfg.Board.Project, code(config.FileName), preset)
	w.para("Use `gh dojo <command> --help` for refusals or missing flags and `gh dojo doctor` for setup problems.")

	d.repos(w)
	d.statuses(w)
	d.verbs(w)
	d.reading(w)
	d.writing(w)
	d.errors(w)
	return w.b.String()
}

// multiRepo reports whether the board takes issues from several
// repositories: only then does the doc explain how to name an issue of
// another one.
func (d *agentDoc) multiRepo() bool { return len(d.cfg.Board.Repos) > 1 }

// repos says how commands name issues, of the default repository and of
// others: nothing when the board has one repository, where a number is
// the only way an agent would name one.
func (d *agentDoc) repos(w *mdWriter) {
	if !d.multiRepo() {
		return
	}
	def := code(d.cfg.Board.Repos[0])
	newRepo := ""
	if d.hasCommand("new") {
		newRepo = " `gh dojo new --repo owner/repo` creates an issue in another repository of `board.repos`."
	}
	w.para("A bare `12` or `#12` is an issue of %s; an issue of any other repository is `owner/repo#12` or its "+
		"URL, wherever a command takes an issue: verbs and their batches, `show`, `comment`, both sides of "+
		"`block` and `unblock`, `--by` and `--blocked-by`.%s The text names an issue of %s `#12` and any other "+
		"`owner/repo#12`; the JSON always writes `owner/repo#12`, and each issue has its `repo`. Free text in "+
		"`--by` goes into the comment as is, so on an issue of another repository a `#12` in it links there.",
		def, newRepo, def)
}

func (d *agentDoc) verbs(w *mdWriter) {
	w.heading(1, "Verbs")
	if len(d.p.Verbs) == 0 {
		w.para("This project has no verbs: they are added under `[verbs]` in %s.", code(config.FileName))
		return
	}
	w.para("Run `gh dojo <verb> N…` on one or more issues. Failures are skipped and reported. " +
		"`--dry-run` previews changes. Use `--show` only with a single issue to include its card. Trust the confirmation without rereading.")

	rows := []string{"| Verb | When | From | To | Arguments and effects |", "| --- | --- | --- | --- | --- |"}
	var rules []string
	// A configured status, label or instruction may contain table delimiters.
	escape := strings.NewReplacer("\\", "\\\\", "|", "\\|", "\r\n", " ", "\n", " ", "\r", " ")
	for i, pv := range d.p.Verbs {
		v := d.cfg.Verbs[i]
		from, to := "any", "unchanged"
		if len(pv.From) > 0 {
			from = strings.Join(pv.From, ", ")
		}
		if pv.To != nil {
			to = *pv.To
		}
		cells := []string{code(v.Name), v.When, from, to, d.facts(pv)}
		for j, cell := range cells {
			cells[j] = escape.Replace(cell)
		}
		rows = append(rows, "| "+strings.Join(cells, " | ")+" |")
		for _, rule := range d.rules(v) {
			rules = append(rules, code(v.Name)+" — "+rule)
		}
	}
	w.block(strings.Join(rows, "\n"))
	w.list(rules)
}

// Omit comment templates and the milestone effect already explained by its flag.
func (d *agentDoc) facts(pv processVerbJSON) string {
	pv.Effects = slices.DeleteFunc(slices.Clone(pv.Effects), func(e string) bool {
		return strings.HasPrefix(e, `comments "`) || e == milestoneArgEffect
	})
	return pv.facts()
}

// rules says what an agent must do about the verb's checks and effects
// beyond describe's line: one sentence each.
func (d *agentDoc) rules(v config.Verb) []string {
	var r []string
	if v.Confirm {
		r = append(r, "Without `--yes` this exits 2. Add it only with explicit user approval.")
	}
	// verbsFor names the verbs that add (remove false) or remove each
	// label: " `hold` adds `on-hold`."
	verbsFor := func(labels []string, remove bool) string {
		does := " adds "
		if remove {
			does = " removes "
		}
		s := ""
		for _, name := range labels {
			if verbs := labelVerbs(d.cfg, v, name, remove); len(verbs) > 0 {
				s += " " + render.JoinWords(codeEach(verbs), "or") + does + code(name) + "."
			}
		}
		return s
	}
	if len(v.FromLabels) > 0 {
		r = append(r, "Requires "+labelNames(v.FromLabels, "and", code)+". Check `gh dojo show N`."+verbsFor(v.FromLabels, false)+
			" Never add labels to bypass this check.")
	}
	if len(v.RefuseLabels) > 0 {
		r = append(r, "Refused with "+labelNames(v.RefuseLabels, "or", code)+"."+
			verbsFor(v.RefuseLabels, true)+" Never remove labels to bypass this check.")
	}
	switch v.Blockers {
	case config.BlockersWarn:
		r = append(r, "The verb warns about unresolved blockers but still runs. Check `--show` and decide whether to proceed or ask the user.")
	case config.BlockersDeny:
		r = append(r, "Unresolved blockers prevent the move. Check `gh dojo show N`.")
	case config.BlockersLink:
		r = append(r, "`--by 12` links blocker #12. Free text only goes in the comment.")
	}
	switch v.SubIssues {
	case config.BlockersWarn:
		r = append(r, "Unresolved sub-issues trigger a warning but the verb runs. Check `gh dojo show N` and finish them first or ask the user.")
	case config.BlockersDeny:
		r = append(r, "Unresolved sub-issues prevent the move. Check `gh dojo show N` and finish them first or ask the user.")
	}
	if v.ChecksSubIssues() && (v.Close != "" || config.HasStatus(d.cfg.Statuses.Resolved, v.To)) {
		r = append(r, fmt.Sprintf("In one run with its sub-issues (`gh dojo %s 40 41 42`) the sub-issues it "+
			"moves count as resolved: they go first, and the parent is refused only if one of them is.", v.Name))
	}
	if v.AssignArg {
		r = append(r, fmt.Sprintf("`--%s <login>` (`@me` is you): ask the user whom to assign if you do not know.",
			config.ArgAssignee))
	}
	if v.MilestoneArg {
		r = append(r, fmt.Sprintf("Use `--%s` with a title, unique prefix or `%s` to clear. Ask if unsure.", config.ArgMilestone, workflow.NoMilestone))
	}
	if v.ClosesDuplicate() {
		r = append(r, fmt.Sprintf("`--%s 17` names the original: the issue is closed as its duplicate and "+
			"GitHub links the two.", config.ArgOf))
	}
	if releaseFinishes(d.cfg, v) && d.hasCommand("release") {
		r = append(r, d.releaseRule(v))
	}
	return r
}

// releaseRule points to gh dojo release for verb v: its details
// are in release --help, needed only when a release is made.
func (d *agentDoc) releaseRule(v config.Verb) string {
	return fmt.Sprintf("Preview with `gh dojo release <tag> --verb %s --dry-run`. Read `gh dojo release --help` before releasing.", v.Name)
}

// verbsFrom lists the verbs that can start from status s.
func (d *agentDoc) verbsFrom(s string) []string {
	var names []string
	for _, v := range d.cfg.Verbs {
		if config.HasStatus(v.From, s) {
			names = append(names, v.Name)
		}
	}
	return names
}

func (d *agentDoc) statuses(w *mdWriter) {
	st := d.cfg.Statuses
	var items []string
	if st.Initial != "" {
		items = append(items, fmt.Sprintf("Issues off the board or without a status count as %s.",
			code(st.Initial)))
	}
	if len(st.Final) > 0 {
		items = append(items, fmt.Sprintf("Final: %s.", codes(st.Final)))
	}
	// Where a parent goes and a blocker whose status was not read are left
	// to the commands' own lines: they say both when it happens.
	if len(st.Resolved) > 0 {
		items = append(items, fmt.Sprintf("A blocker is resolved when it is closed or in %s.",
			strings.Join(codeEach(st.Resolved), " or ")))
	} else {
		items = append(items, "A blocker is resolved only when it is closed.")
	}
	if slices.ContainsFunc(d.cfg.Verbs, config.Verb.ChecksSubIssues) {
		items = append(items, "The same applies to sub-issues.")
	}
	if d.cfg.Parents.Rollup {
		items = append(items, "Never move parents manually. They follow sub-issues automatically (`parent of #41`).")
	}
	w.heading(1, "Lifecycle")
	if path, verbs, skip := d.lifecycle(); len(path) > 1 {
		steps := make([]string, len(path))
		for i, st := range path {
			steps[i] = code(st)
			if skip[i] {
				steps[i] = "(" + steps[i] + ")"
			}
		}
		line := strings.Join(steps, " → ") + ", through " + codes(verbs) + "."
		if slices.Contains(skip, true) {
			line += " A status in parentheses may be skipped."
		}
		w.para("%s", line)
	}
	w.list(items)
}

// maxLifecycleSteps bounds the search for the lifecycle path.
const maxLifecycleSteps = 100_000

// lifecycle is the longest way through the statuses, as describe's
// from → to lines draw them: from the initial status, along verbs with a
// from list and a target, preferably ending in a final status. skip marks
// the statuses on it that a verb jumps over, but for a verb from the
// initial status straight to a final one. Verbs from any status are
// left out: they lead anywhere. Nil without an initial status.
func (d *agentDoc) lifecycle() (path, verbs []string, skip []bool) {
	cfg := d.cfg
	start := cfg.Statuses.Initial
	if start == "" {
		return nil, nil, nil
	}
	type edge struct{ to, verb string }
	next := map[string][]edge{} // by the status in lower case: statuses match regardless of case
	for _, v := range cfg.Verbs {
		for _, f := range v.From {
			if v.To != "" && !config.SameStatus(f, v.To) {
				next[strings.ToLower(f)] = append(next[strings.ToLower(f)], edge{v.To, v.Name})
			}
		}
	}
	index := func(p []string, s string) int {
		return slices.IndexFunc(p, func(x string) bool { return config.SameStatus(x, s) })
	}
	final := func(p []string) bool { return config.HasStatus(cfg.Statuses.Final, p[len(p)-1]) }
	better := func(p []string) bool {
		switch {
		case path == nil:
			return true
		case final(p) != final(path):
			return final(p)
		}
		return len(p) > len(path)
	}
	steps := 0
	cur, curVerbs := []string{start}, []string{}
	var walk func()
	walk = func() {
		if steps++; steps > maxLifecycleSteps {
			return
		}
		if better(cur) {
			path, verbs = slices.Clone(cur), slices.Clone(curVerbs)
		}
		for _, e := range next[strings.ToLower(cur[len(cur)-1])] {
			if index(cur, e.to) >= 0 {
				continue
			}
			cur, curVerbs = append(cur, e.to), append(curVerbs, e.verb)
			walk()
			cur, curVerbs = cur[:len(cur)-1], curVerbs[:len(curVerbs)-1]
		}
	}
	walk()
	skip = make([]bool, len(path))
	for a := range path { // a verb from path[a] to path[b] skips what is between
		for _, e := range next[strings.ToLower(path[a])] {
			if a == 0 && config.HasStatus(cfg.Statuses.Final, e.to) {
				// From the initial status straight to a final one is a way
				// around the work, such as an issue opened for work already
				// shipped, not a step of it to skip (#98).
				continue
			}
			for i := a + 1; i < index(path, e.to); i++ {
				skip[i] = true
			}
		}
	}
	return path, slices.Compact(verbs), skip
}

func (d *agentDoc) reading(w *mdWriter) {
	filters := "`--mine`, `--label <label>`"
	if d.cfg.SprintField() != "" {
		filters += ", `--sprint current`"
	}
	var items []string
	if d.hasCommand("next") {
		items = append(items, d.nextItem())
	}
	items = append(items,
		"Read `gh dojo show N` before working"+d.takeNote()+". The card includes the last "+
			strconv.Itoa(defaultShownComments)+" comments. Use `--comments all` for the thread or `--full` for uncut output, also with verbs.",
		"`gh dojo list` groups open, non-final issues by status. Filter with `--status \"<status>\"` or `--status none`.")
	// Measured on a sandbox board: items and items(query:) catch up 1.5 to
	// 3.5 s after a write, the issue itself at once (#54).
	lists := "`gh dojo list`"
	if d.hasCommand("next") {
		lists = "`gh dojo next` and " + lists
	}
	items = append(items, "Filters for "+lists+" include "+filters+". Lists may lag writes by seconds. Verify with `gh dojo show N`.")
	w.heading(1, "Reading")
	w.list(items)
}

// hasCommand reports whether this build has the built-in command name.
func (d *agentDoc) hasCommand(name string) bool {
	return slices.Contains(d.cmds, name)
}

// takeVerb is the verb that takes an issue: the first one from the
// initial status, "" when none.
func (d *agentDoc) takeVerb() string {
	if d.cfg.Statuses.Initial == "" {
		return ""
	}
	if take := d.verbsFrom(d.cfg.Statuses.Initial); len(take) > 0 {
		return take[0]
	}
	return ""
}

// takeNote points show's reader at the take verb's --show: taking an
// issue and reading it is one command (#57).
func (d *agentDoc) takeNote() string {
	take := d.takeVerb()
	if take == "" {
		return ""
	}
	return ", or take and read together with " + code("gh dojo "+take+" N --show")
}

// nextItem explains gh dojo next, when this build has it.
func (d *agentDoc) nextItem() string {
	cfg := d.cfg
	where := "without a status"
	if s := cfg.Statuses.Initial; s != "" {
		where = "in " + code(s) + " or without a status"
	}
	return "`gh dojo next` suggests open, unblocked issues " + where + " in board order (" +
		strconv.Itoa(defaultNextLimit) + " by default, `--limit N`). `--all` includes blocked issues."
}

func (d *agentDoc) writing(w *mdWriter) {
	cfg := d.cfg
	// The types are the repository's labels, not the config's: the skill
	// names the prefix and leaves the list to new's error, which stays true.
	typ, types := "<label>", ""
	if p := cfg.Labels.TypePrefix; p != "" {
		typ = "<type>"
		types = " `--type bug` is the label " + code(p+"bug") + ". Unknown types trigger a list of valid types."
	}
	status := ""
	if cfg.Statuses.Initial != "" {
		status = " in " + code(cfg.Statuses.Initial)
	}
	// new's other flags are named here, so that one of them does not cost
	// a read of new --help, the longest one.
	more := "`--label <label>`, `--assignee @me`, `--milestone <title>`, `--blocked-by N`, `--parent N`"
	if cfg.Labels.AreaPrefix != "" {
		more = "`--area <area>`, " + more
	}
	w.heading(1, "Creating and linking issues")
	parent := "Link existing sub-issues with `gh issue edit N --parent M`"
	if cfg.Parents.Rollup {
		parent += ", then run `gh dojo parents --fix`"
	}
	items := []string{
		"`gh dojo new \"<title>\" --type " + typ + " --body \"…\"` creates the issue and adds it to the board" + status +
			". For long bodies use `--body-file <file>` or `--body-file -` (stdin). Also supports " + more + "." + types,
		"`gh dojo comment N \"text\"`, `gh dojo block N --by M` and `gh dojo unblock N --by M` preserve status.",
		parent + ".",
	}
	switch kw := keywordExample(cfg.Release.Keywords); {
	case !d.hasCommand("release"):
	case cfg.Release.Suffix:
		items = append(items, "A commit for an issue names it in parentheses at the end of its first line, "+
			"`fix: login limit (#12)`, several as `(#12, #13)`: that is how `gh dojo release` finds the issues "+
			"a release includes.")
	case kw != "":
		// Off by default, so an agent used to suffixes elsewhere writes
		// them here too (#93).
		items = append(items, "For `gh dojo release` to find direct commits, include "+code(kw+" #12")+" in the message. A trailing `(#12)` does not count.")
	}
	w.list(items)
}

// errors distinguishes retries of new from commands that skip applied effects.
func (d *agentDoc) errors(w *mdWriter) {
	w.heading(1, "Errors and repeats")
	w.para("On an error, do what its `fix:` line says. Exit code 2 is a process check refusing: never work " +
		"around it (do not move the status another way). Ask the user. On 4 (network, rate limit or auth), " +
		"wait before retrying. On 5 (partially applied), retry to finish the remaining work. " +
		"Except for `new`, repeat the same command. It skips applied changes.")
	w.para("If `new` may have created an issue, repeat the original title and flags with `--resume N` "+
		"to finish issue N without creating a duplicate. If the number is unknown, search GitHub by author "+
		"and title first. Without `--resume`, `new` checks only the repository's %d newest open issues "+
		"across all authors and can miss an older issue.", issue.NewDedupWindow)
}
