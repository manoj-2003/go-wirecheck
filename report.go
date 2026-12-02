package wirecheck

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// TextOptions controls WriteText output.
type TextOptions struct {
	// Color adds ANSI colors: red for breaking, yellow for potentially
	// breaking, magenta for warnings and gray for info.
	Color bool
}

const (
	ansiReset   = "\x1b[0m"
	ansiBoldRed = "\x1b[1;31m"
	ansiYellow  = "\x1b[33m"
	ansiMagenta = "\x1b[35m"
	ansiGray    = "\x1b[90m"
	ansiGreen   = "\x1b[32m"
)

var severityColors = [...]string{
	Info:      ansiGray,
	Warning:   ansiMagenta,
	Potential: ansiYellow,
	Breaking:  ansiBoldRed,
}

func paint(on bool, color, s string) string {
	if !on {
		return s
	}
	return color + s + ansiReset
}

// WriteText writes changes as an aligned, human-readable table followed by
// a summary line.
func WriteText(w io.Writer, changes []Change, opts TextOptions) error {
	if len(changes) == 0 {
		_, err := fmt.Fprintln(w, paint(opts.Color, ansiGreen, "No JSON wire changes found."))
		return err
	}
	// Pad by hand: text/tabwriter would count color codes as text width.
	var wSev, wPath, wRule int
	for _, c := range changes {
		wSev = max(wSev, len(c.Severity.String()))
		wPath = max(wPath, len(c.Path))
		wRule = max(wRule, len(c.Rule))
	}
	var b strings.Builder
	for _, c := range changes {
		sev := fmt.Sprintf("%-*s", wSev, strings.ToUpper(c.Severity.String()))
		fmt.Fprintf(&b, "%s  %-*s  %-*s  %s\n",
			paint(opts.Color, severityColors[c.Severity], sev),
			wPath, c.Path, wRule, c.Rule, c.Message)
	}
	b.WriteString("\n")
	b.WriteString(summary(changes, opts.Color))
	b.WriteString("\n")
	_, err := io.WriteString(w, b.String())
	return err
}

// WriteJSON writes changes as an indented JSON array.
func WriteJSON(w io.Writer, changes []Change) error {
	if changes == nil {
		changes = []Change{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(changes)
}

// Summary returns a one-line count of changes by severity.
func Summary(changes []Change) string { return summary(changes, false) }

func summary(changes []Change, color bool) string {
	var n [len(severityNames)]int
	for _, c := range changes {
		n[c.Severity]++
	}
	part := func(sev Severity, label string) string {
		s := fmt.Sprintf("%d %s", n[sev], label)
		if n[sev] == 0 {
			return s
		}
		return paint(color, severityColors[sev], s)
	}
	return strings.Join([]string{
		part(Breaking, "breaking"),
		part(Potential, "potentially breaking"),
		part(Warning, "warnings"),
		part(Info, "info"),
	}, ", ")
}

// Worst returns the highest severity in changes, and false if there are none.
func Worst(changes []Change) (Severity, bool) {
	if len(changes) == 0 {
		return 0, false
	}
	worst := Info
	for _, c := range changes {
		worst = max(worst, c.Severity)
	}
	return worst, true
}
