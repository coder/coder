package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"sort"
	"strings"

	"golang.org/x/xerrors"
)

//go:embed index.html.tmpl
var indexTemplate string

// renderHTML returns the single-file dashboard with the matrix embedded.
func renderHTML(m *Matrix) ([]byte, error) {
	// json.Marshal escapes <, >, and &, so the data cannot close the script
	// element it is embedded in.
	data, err := json.Marshal(m)
	if err != nil {
		return nil, xerrors.Errorf("marshal matrix: %w", err)
	}
	tmpl, err := template.New("index").Parse(indexTemplate)
	if err != nil {
		return nil, xerrors.Errorf("parse dashboard template: %w", err)
	}
	var out bytes.Buffer
	err = tmpl.Execute(&out, map[string]any{
		"GeneratedAt": m.GeneratedAt,
		"Commit":      m.Commit,
		// #nosec G203 -- The value is JSON produced by json.Marshal above.
		"Data": template.JS(data),
	})
	if err != nil {
		return nil, xerrors.Errorf("render dashboard: %w", err)
	}
	return out.Bytes(), nil
}

func code(s string) string { return "`" + s + "`" }

func codeList(values []string) string {
	if len(values) == 0 {
		return ""
	}
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = code(v)
	}
	return strings.Join(quoted, ", ")
}

// table writes a Markdown table. Cells are padded so the source stays
// readable as plain text.
func table(b *strings.Builder, header []string, rows [][]string) {
	widths := make([]int, len(header))
	for i, h := range header {
		widths[i] = len(h)
	}
	for _, row := range rows {
		for i, cell := range row {
			widths[i] = max(widths[i], len(cell))
		}
	}
	line := func(cells []string) {
		_, _ = b.WriteString("|")
		for i, cell := range cells {
			_, _ = b.WriteString(" " + cell + strings.Repeat(" ", widths[i]-len(cell)) + " |")
		}
		_, _ = b.WriteString("\n")
	}
	line(header)
	_, _ = b.WriteString("|")
	for _, w := range widths {
		_, _ = b.WriteString(strings.Repeat("-", w+2) + "|")
	}
	_, _ = b.WriteString("\n")
	for _, row := range rows {
		line(row)
	}
	_, _ = b.WriteString("\n")
}

func countBy(ops []Operation, key func(Operation) string) map[string]int {
	counts := make(map[string]int)
	for _, op := range ops {
		counts[key(op)]++
	}
	return counts
}

func opName(op Operation) string {
	return code(strings.ToUpper(op.Method) + " " + op.Path)
}

// requiredCell lists the required pairs. A pair no scope grants is bold, a
// pair only some requests needed is marked with "?", and a pair applied as a
// list filter with "~".
func requiredCell(op Operation) string {
	parts := make([]string, 0, len(op.Required))
	for _, pair := range op.Required {
		cell := code(pair.Name())
		if !pair.External {
			cell = "**" + cell + "**"
		}
		if pair.Conditional {
			cell += "?"
		}
		if pair.Filter {
			cell += "~"
		}
		parts = append(parts, cell)
	}
	return strings.Join(parts, " ")
}

func writes(names []string) []string {
	var out []string
	for _, name := range names {
		_, action, _ := strings.Cut(name, ":")
		if classOf(action) != ClassRead {
			out = append(out, name)
		}
	}
	return out
}

// renderMarkdown returns the point-in-time report.
func renderMarkdown(m *Matrix) string {
	var b strings.Builder
	write := func(s string) { _, _ = b.WriteString(s) }
	writef := func(format string, args ...any) { _, _ = fmt.Fprintf(&b, format, args...) }
	apiKeyOps := make([]Operation, 0, len(m.Operations))
	for _, op := range m.Operations {
		if op.APIKey {
			apiKeyOps = append(apiKeyOps, op)
		}
	}

	write("# Scoped API key coverage matrix\n\n")
	writef("Generated on %s from commit `%s`.\n\n", m.GeneratedAt, m.Commit)
	write(`This report lists, for every REST operation in ` + "`coderd/apidoc/swagger.json`" + `, the RBAC
` + "`resource:action`" + ` pairs the operation requires, whether an API key can request
scopes that grant them (` + "`coderd/rbac/scopes_catalog.go`" + `), and whether the
required actions match the HTTP method.

## How to read this report

Required pairs come from two sources:

- **Recorded**: the authorization checks made as the requesting user while
  the ` + "`coderd`" + ` and ` + "`enterprise/coderd`" + ` test suites ran, taken from requests
  that succeeded. Exact for the requests tests make, including router
  middleware.
- **Static**: the checks reachable from the handler in source. Used alone
  when no test calls the operation successfully. It covers every branch, so
  it over-reports, and it does not follow router middleware, so it can miss
  reads made while resolving path parameters.

Scope status:

| Status       | Meaning                                                                     |
|--------------|-----------------------------------------------------------------------------|
| ` + "`covered`" + `    | A low-level scope grants every required pair.                               |
| ` + "`partial`" + `    | Some required pairs have no scope. Only ` + "`coder:all`" + ` can call the operation. |
| ` + "`uncovered`" + `  | No required pair has a scope. Only ` + "`coder:all`" + ` can call the operation.      |
| ` + "`unenforced`" + ` | Recorded requests made no check as the user. Any scoped key can call it.    |
| ` + "`unknown`" + `    | No test calls it and static analysis found no check as the user.            |
| ` + "`n/a`" + `        | Not authenticated with an API key.                                          |

Method status compares action classes with the HTTP method. Read class is
` + "`read`, `read_personal`, `read_secret`, `view_insights`" + `. ` + "`GET`" + ` expects only
read class. ` + "`POST`" + ` expects a create action, ` + "`PUT`" + ` and ` + "`PATCH`" + ` an update action,
` + "`DELETE`" + ` a delete action; incidental reads are ignored.

| Status              | Meaning                                                                          |
|---------------------|----------------------------------------------------------------------------------|
| ` + "`match`" + `             | The expected class is among the required actions.                                |
| ` + "`mismatch`" + `          | A ` + "`GET`" + ` writes, or a mutating method needs a write action of another class.      |
| ` + "`custom`" + `            | Only domain actions (` + "`start`, `stop`, `ssh`, `use`, `share`, `assign`" + `, ...) apply. |
| ` + "`read-only-write`" + `   | A mutating method needs only read-class actions.                                 |
| ` + "`n/a`" + `               | No required pair, or not authenticated with an API key.                          |

In the Required column, a **bold** pair has no scope, ` + "`?`" + ` marks a pair that only
some recorded requests needed, and ` + "`~`" + ` marks a pair applied as a list filter: a
key without it gets fewer results, not an error.

A ` + "`?`" + ` pair depends on the data (a dormant workspace, an optional field) or is
an optional probe, such as "may the caller also edit this". Scope status and
the method status of a ` + "`GET`" + ` rest on the pairs at least half of the recorded
requests needed, or on all pairs when there is no such pair. The method status
of a mutating method rests on every pair, because its write is often reached
by only some requests.

Confidence is ` + "`both`" + ` when recorded and static agree on every pair that is not
read class, ` + "`recorded`" + ` when only recorded data exists or the two disagree, and
` + "`static`" + ` when no test calls the operation.

`)

	// Summary.
	write("## Summary\n\n")
	writef("- %d operations in swagger, %d authenticated with an API key.\n", len(m.Operations), len(apiKeyOps))
	recordedOps := 0
	for _, op := range apiKeyOps {
		if op.OKRequests > 0 {
			recordedOps++
		}
	}
	writef("- %d of those %d were called successfully by a test; the rest rely on static analysis.\n", recordedOps, len(apiKeyOps))
	external, total := 0, 0
	for _, resource := range m.Catalog {
		for _, action := range resource.Actions {
			total++
			if action.External {
				external++
			}
		}
	}
	writef("- %d of %d RBAC `resource:action` pairs are requestable as a scope.\n\n", external, total)

	summary := func(title string, order []string, key func(Operation) string) {
		counts := countBy(apiKeyOps, key)
		rows := make([][]string, 0, len(order))
		for _, name := range order {
			share := 0.0
			if len(apiKeyOps) > 0 {
				share = 100 * float64(counts[name]) / float64(len(apiKeyOps))
			}
			rows = append(rows, []string{code(name), fmt.Sprint(counts[name]), fmt.Sprintf("%.0f%%", share)})
		}
		table(&b, []string{title, "Operations", "Share"}, rows)
	}
	summary("Scope status", []string{ScopeCovered, ScopePartial, ScopeUncovered, ScopeUnenforced, ScopeUnknown},
		func(op Operation) string { return op.ScopeStatus })
	summary("Method status", []string{MethodMatch, MethodCustom, MethodMismatch, MethodReadOnlyWrite, MethodNotApplicable},
		func(op Operation) string { return op.MethodStatus })
	summary("Confidence", []string{ConfidenceBoth, ConfidenceRecorded, ConfidenceStatic, ConfidenceNone},
		func(op Operation) string { return op.Confidence })

	// Catalog.
	write("## Scope catalog coverage\n\n")
	write("Every RBAC resource and its actions. The number after an action is how many API key operations require it.\n\n")
	rows := make([][]string, 0, len(m.Catalog))
	for _, resource := range m.Catalog {
		var requestable, internal []string
		for _, action := range resource.Actions {
			cell := fmt.Sprintf("%s (%d)", code(action.Action), action.Operations)
			if action.External {
				requestable = append(requestable, cell)
			} else {
				internal = append(internal, cell)
			}
		}
		wildcard := ""
		if resource.Wildcard {
			wildcard = "yes"
		}
		rows = append(rows, []string{code(resource.Resource), wildcard, strings.Join(requestable, ", "), strings.Join(internal, ", ")})
	}
	table(&b, []string{"Resource", "`:*` scope", "Requestable actions", "Internal-only actions"}, rows)

	// Findings.
	write("## Findings\n\n")
	finding := func(title, intro string, match func(Operation) bool) {
		var rows [][]string
		for _, op := range apiKeyOps {
			if match(op) {
				rows = append(rows, []string{opName(op), requiredCell(op), code(op.Confidence)})
			}
		}
		writef("### %s (%d)\n\n%s\n\n", title, len(rows), intro)
		if len(rows) == 0 {
			write("None.\n\n")
			return
		}
		table(&b, []string{"Operation", "Required", "Confidence"}, rows)
	}
	finding("Unenforced operations",
		"Operations that succeeded in tests without any check as the requesting user. A key with any scope can call them. Some are intentional, such as build info or the caller's own identity.",
		func(op Operation) bool { return op.ScopeStatus == ScopeUnenforced })
	finding("Mutating operations that need only read access",
		"A `POST`, `PUT`, `PATCH`, or `DELETE` whose only checks as the user are read class. A read scope is enough to call them. The write may run under a system subject or change nothing persistent.",
		func(op Operation) bool { return op.MethodStatus == MethodReadOnlyWrite })
	finding("Method and action mismatches",
		"A `GET` that needs a write action, or a mutating method that needs a write action of a class other than the one its method implies.",
		func(op Operation) bool { return op.MethodStatus == MethodMismatch })

	// Missing scopes.
	type missing struct {
		name    string
		blocked int
		sole    int
	}
	bySope := make(map[string]*missing)
	for _, op := range apiKeyOps {
		for _, name := range op.MissingScopes {
			entry, ok := bySope[name]
			if !ok {
				entry = &missing{name: name}
				bySope[name] = entry
			}
			entry.blocked++
			if len(op.MissingScopes) == 1 {
				entry.sole++
			}
		}
	}
	missingList := make([]*missing, 0, len(bySope))
	for _, entry := range bySope {
		missingList = append(missingList, entry)
	}
	sort.Slice(missingList, func(i, j int) bool {
		if missingList[i].blocked != missingList[j].blocked {
			return missingList[i].blocked > missingList[j].blocked
		}
		return missingList[i].name < missingList[j].name
	})
	writef("### Missing scopes (%d)\n\n", len(missingList))
	write("Pairs that operations require and no scope grants. \"Blocked\" counts the operations that need the pair. \"Sole blocker\" counts those where it is the only missing pair, so adding the scope alone makes them `covered`.\n\n")
	rows = rows[:0]
	for _, entry := range missingList {
		rows = append(rows, []string{code(entry.name), fmt.Sprint(entry.blocked), fmt.Sprint(entry.sole)})
	}
	if len(rows) == 0 {
		write("None.\n\n")
	} else {
		table(&b, []string{"Missing scope", "Blocked", "Sole blocker"}, rows)
	}

	// Disagreements.
	rows = nil
	for _, op := range apiKeyOps {
		if op.Confidence != ConfidenceRecorded || op.Handler == "" {
			continue
		}
		var recordedOnly []string
		for _, pair := range op.Required {
			if pair.Source == sourceRecorded && pair.Class != ClassRead {
				recordedOnly = append(recordedOnly, pair.Name())
			}
		}
		staticOnly := writes(op.StaticOnly)
		if len(recordedOnly) == 0 && len(staticOnly) == 0 {
			continue
		}
		rows = append(rows, []string{opName(op), codeList(recordedOnly), codeList(staticOnly)})
	}
	writef("## Recorded and static disagreements (%d)\n\n", len(rows))
	write("Operations where the two sources differ on a pair that is not read class. \"Recorded only\" usually means the check is made in router middleware or behind an interface static analysis does not follow. \"Static only\" usually means a branch no test takes. The matrix uses the recorded pairs.\n\n")
	if len(rows) == 0 {
		write("None.\n\n")
	} else {
		table(&b, []string{"Operation", "Recorded only", "Static only"}, rows)
	}

	// Full matrix.
	write("## Full matrix\n\n")
	tags := make(map[string][]Operation)
	var tagNames []string
	for _, op := range apiKeyOps {
		if _, ok := tags[op.Tag]; !ok {
			tagNames = append(tagNames, op.Tag)
		}
		tags[op.Tag] = append(tags[op.Tag], op)
	}
	sort.Strings(tagNames)
	for _, tag := range tagNames {
		writef("### %s\n\n", tag)
		rows = nil
		for _, op := range tags[tag] {
			rows = append(rows, []string{
				strings.ToUpper(op.Method),
				code(op.Path),
				requiredCell(op),
				codeList(op.Composites),
				code(op.ScopeStatus),
				code(op.MethodStatus),
				code(op.Confidence),
			})
		}
		table(&b, []string{"Method", "Path", "Required", "Composite scopes", "Scope", "Method match", "Confidence"}, rows)
	}

	// Appendix.
	write("## Appendix\n\n### Operations not authenticated with an API key\n\n")
	rows = nil
	for _, op := range m.Operations {
		if !op.APIKey {
			rows = append(rows, []string{opName(op), op.Security})
		}
	}
	table(&b, []string{"Operation", "Authentication"}, rows)

	write("### Operations no test calls successfully\n\n")
	rows = nil
	for _, op := range apiKeyOps {
		if op.OKRequests == 0 {
			rows = append(rows, []string{opName(op), code(op.ScopeStatus), codeList(op.Unresolved)})
		}
	}
	if len(rows) == 0 {
		write("None.\n\n")
	} else {
		table(&b, []string{"Operation", "Scope", "Unresolved by static analysis"}, rows)
	}

	write("### Recorded routes without a swagger operation\n\n")
	if len(m.UnmatchedRoutes) == 0 {
		write("None.\n")
	} else {
		for _, route := range m.UnmatchedRoutes {
			write("- " + code(route) + "\n")
		}
	}
	return b.String()
}
