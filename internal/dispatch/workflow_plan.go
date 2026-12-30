package dispatch

import (
	"regexp"
	"strings"
)

// The patterns below port plan_section and plan_workflow_paths from
// agent-workflow's scripts/lib/plan-workflows.sh, which /gh:implement stops on.
// Keep the two in step: a plan only one of them flags is dispatched by one door
// and refused at the other.
var (
	fenceLineRE = regexp.MustCompile("^[ \t]*(`{3,}|~{3,})(.*)$")
	// planOpenRE accepts every heading level Eligible does (planHeadingRE), not
	// just h2 like the script: otherwise an h3 plan is eligible and unscanned.
	planOpenRE  = regexp.MustCompile(`(?i)^#{2,6}\s*implementation plan`)
	planCloseRE = regexp.MustCompile(`^## (?:Acceptance Criteria|Assumptions|Consequences|Spec|Spec & Implementation Plan)\s*$`)

	fileLabelRE      = regexp.MustCompile(`^\s*[-*]?\s*\**(?:Create|Modify|Edit|Delete|Rename|Test)\**:`)
	qualifiedLabelRE = regexp.MustCompile(`^\**(?:Create|Modify|Edit|Delete|Rename|Test) \([^)]*\)\**:`)
	testLabelRE      = regexp.MustCompile(`^\**Test`)
	untouchedLabelRE = regexp.MustCompile(`^\**(?:Read|Do not )[^:]*:`)
	filesLabelRE     = regexp.MustCompile(`(?i)^\**files(?: \([^)]*\))?\**:`)
	labelRE          = regexp.MustCompile(`^[^:]*:\**\s*`)
	bulletRE         = regexp.MustCompile(`^\s*[-*]\s+`)
	checkboxRE       = regexp.MustCompile(`^\s*[-*]\s+\[[ xX]\]`)
	pathItemRE       = regexp.MustCompile("^(?:\\**`|[A-Za-z0-9_.*/-]+(?:\\s+(?:—|–|--)\\s.*)?$)")

	commentaryRE   = regexp.MustCompile(`\s(?:—|–|--)\s.*$`)
	codeSpanRE     = regexp.MustCompile("`[^`]+`")
	workflowPathRE = regexp.MustCompile(`\.github/workflows/[A-Za-z0-9._*/-]+`)
)

// PlanWritesWorkflows reports whether the implementation plan in an issue body
// creates, edits or deletes a file under .github/workflows/. Only file-list
// entries count; a path in prose, a code block or a Test: entry is not a write.
func PlanWritesWorkflows(body string) bool {
	s := fileEntryScanner{hiddenBelow: -1}
	for _, line := range planLines(body) {
		s.scan(line)
	}
	return s.found
}

// planLines returns the unfenced lines of the body's plan section. Only a
// heading /enrich writes around the plan closes it: the plan has h2 sections of
// its own.
func planLines(body string) []string {
	var out []string
	inPlan := false
	for _, line := range unfencedLines(body) {
		switch {
		case planOpenRE.MatchString(line):
			inPlan = true
		case planCloseRE.MatchString(line):
			inPlan = false
		}
		if inPlan {
			out = append(out, line)
		}
	}
	return out
}

// unfencedLines drops fenced code blocks. A fence closes only on the same
// character, at least as long as its opener and with nothing after it.
func unfencedLines(text string) []string {
	var out []string
	fence := ""
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		m := fenceLineRE.FindStringSubmatch(line)
		switch {
		case m == nil && fence == "":
			out = append(out, line)
		case m == nil:
		case fence == "":
			fence = m[1]
		case m[1][0] == fence[0] && len(m[1]) >= len(fence) && strings.TrimSpace(m[2]) == "":
			fence = ""
		}
	}
	return out
}

// fileEntryScanner walks a plan's lines and records whether a file-list entry
// writes a workflow file.
type fileEntryScanner struct {
	inFiles bool // under a **Files:** line
	listed  bool // that block already has an entry, so a blank line ends it
	// hiddenBelow is the indent of a Test:/Read:/Do not label; deeper bullets
	// belong to it and are not writes. -1 when there is none.
	hiddenBelow int
	found       bool
}

func (s *fileEntryScanner) scan(line string) {
	switch {
	case fileLabelRE.MatchString(line):
		s.listed = true
		s.labelled(line, strings.TrimLeft(bulletRE.ReplaceAllString(line, ""), " \t"))
	case filesLabelRE.MatchString(line):
		s.openFiles(labelRE.ReplaceAllString(line, ""))
	case !s.inFiles:
	case strings.TrimSpace(line) == "":
		s.inFiles = !s.listed
	case checkboxRE.MatchString(line):
		s.inFiles = false
	case bulletRE.MatchString(line):
		s.bullet(line)
	default:
		s.inFiles = indentOf(line) > 0
	}
}

func (s *fileEntryScanner) openFiles(rest string) {
	s.inFiles, s.listed, s.hiddenBelow = true, rest != "", -1
	if !strings.HasPrefix(strings.ToLower(rest), "none") {
		s.entry(rest)
	}
}

func (s *fileEntryScanner) labelled(line, text string) {
	if testLabelRE.MatchString(text) {
		s.hiddenBelow = indentOf(line)
		return
	}
	s.hiddenBelow = -1
	s.entry(labelRE.ReplaceAllString(text, ""))
}

func (s *fileEntryScanner) bullet(line string) {
	s.listed = true
	if s.hiddenBelow >= 0 && indentOf(line) > s.hiddenBelow {
		return
	}
	s.hiddenBelow = -1
	item := bulletRE.ReplaceAllString(line, "")
	switch {
	case qualifiedLabelRE.MatchString(item):
		s.labelled(line, item)
	case untouchedLabelRE.MatchString(item):
		s.hiddenBelow = indentOf(line)
	case pathItemRE.MatchString(item):
		s.entry(item)
	}
}

// entry reads one file entry. Without backticks the whole text counts: missing
// a real write is the unsafe direction.
func (s *fileEntryScanner) entry(text string) {
	text = commentaryRE.ReplaceAllString(text, "")
	if strings.Contains(text, "`") {
		text = strings.Join(codeSpanRE.FindAllString(text, -1), " ")
	}
	s.found = s.found || workflowPathRE.MatchString(text)
}

func indentOf(line string) int { return len(line) - len(strings.TrimLeft(line, " \t")) }
