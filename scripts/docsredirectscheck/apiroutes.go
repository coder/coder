package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/xerrors"
)

// swaggerRepoPath is the Swagger document the docs site generates the REST API
// endpoint pages from.
const swaggerRepoPath = "coderd/apidoc/swagger.json"

// httpMethods are the operation keys of a path item, in the order the docs
// engine visits them.
var httpMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

// endpoint is the generated docs page of one REST API operation.
type endpoint struct {
	route  string
	method string
	path   string
}

// operation is "METHOD /path", as the docs pages show it.
func (e endpoint) operation() string {
	return strings.ToUpper(e.method) + " " + e.path
}

// apiEndpoints returns the page of every operation the docs site generates from
// a Swagger document, in document order. It mirrors the docs engine's
// apiReferenceRoutes: the page sits under the slug of the operation's first
// tag ("General" when it has none) and is named by the GitHub slug of its
// summary ("METHOD /path" when it has none), numbered within the tag when a
// slug repeats. Operations marked x-apidocgen.skip get no page. It fails where
// the engine would fail the docs build.
func apiEndpoints(data []byte) ([]endpoint, error) {
	var doc struct {
		BasePath json.RawMessage `json:"basePath"`
		Paths    json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, xerrors.Errorf("invalid JSON: %w", err)
	}
	paths, err := orderedObject(doc.Paths)
	if err != nil {
		return nil, xerrors.Errorf("paths: %w", err)
	}
	var base string
	if json.Unmarshal(doc.BasePath, &base) == nil {
		base = strings.TrimRight(base, "/")
	}

	type page struct {
		endpoint
		file string
	}
	var (
		pages    []page
		tags     []string
		sluggers = map[string]*githubSlugger{}
	)
	for _, p := range paths {
		var item map[string]json.RawMessage
		if json.Unmarshal(p.value, &item) != nil || item == nil {
			continue
		}
		route := base + p.key
		for _, method := range httpMethods {
			op, ok := operationFields(item[method])
			if !ok || op.skip {
				continue
			}
			tag := op.tag
			if tagSlug(tag) == "" {
				return nil, xerrors.Errorf("tag %q has no characters to name its page by", tag)
			}
			slugger, ok := sluggers[tag]
			if !ok {
				slugger = newGithubSlugger()
				sluggers[tag] = slugger
				tags = append(tags, tag)
			}
			summary := op.summary
			if !op.hasSummary {
				summary = strings.ToUpper(method) + " " + route
			}
			slug := slugger.slug(summary)
			if slug == "" {
				return nil, xerrors.Errorf("summary %q has no characters to name its page by", summary)
			}
			pages = append(pages, page{
				endpoint: endpoint{method: method, path: route},
				file:     apiReferenceRoute + "/" + tagSlug(tag) + "/" + slug + ".md",
			})
		}
	}

	// The landing, schemas and tag pages are generated beside the operation
	// pages, and the engine refuses two pages on one route.
	fileByRoute := map[string]string{}
	claim := func(file string) (string, error) {
		route := engineRoute(file)
		if other, ok := fileByRoute[route]; ok {
			return "", xerrors.Errorf("%s and %s share the route %s", file, other, route)
		}
		fileByRoute[route] = file
		return route, nil
	}
	generated := []string{apiReferenceRoute + "/index.md", apiReferenceRoute + "/schemas.md"}
	for _, tag := range tags {
		generated = append(generated, apiReferenceRoute+"/"+tagSlug(tag)+".md")
	}
	for _, file := range generated {
		if _, err := claim(file); err != nil {
			return nil, err
		}
	}
	endpoints := make([]endpoint, 0, len(pages))
	for _, p := range pages {
		route, err := claim(p.file)
		if err != nil {
			return nil, err
		}
		p.route = route
		endpoints = append(endpoints, p.endpoint)
	}
	return endpoints, nil
}

type operationInfo struct {
	tag        string
	summary    string
	hasSummary bool
	skip       bool
}

// operationFields reads what names an operation's page. ok is false when the
// value is not an object, which the engine skips.
func operationFields(raw json.RawMessage) (operationInfo, bool) {
	var op map[string]json.RawMessage
	if raw == nil || json.Unmarshal(raw, &op) != nil || op == nil {
		return operationInfo{}, false
	}
	info := operationInfo{tag: "General"}
	var tags []json.RawMessage
	if json.Unmarshal(op["tags"], &tags) == nil && len(tags) > 0 {
		if first, ok := jsonString(tags[0]); ok {
			info.tag = first
		}
	}
	info.summary, info.hasSummary = jsonString(op["summary"])
	var apidocgen map[string]json.RawMessage
	if json.Unmarshal(op["x-apidocgen"], &apidocgen) == nil {
		info.skip = string(apidocgen["skip"]) == "true"
	}
	return info, true
}

// jsonString returns raw as a string, and false when it is not a JSON string.
func jsonString(raw json.RawMessage) (string, bool) {
	var s string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

type keyValue struct {
	key   string
	value json.RawMessage
}

// orderedObject returns the members of a JSON object in document order, which
// encoding/json maps lose. The engine names repeated summaries by that order.
// A missing or non-object value has no members.
func orderedObject(raw json.RawMessage) ([]keyValue, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		if xerrors.Is(err, io.EOF) {
			return nil, nil
		}
		return nil, err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, nil
	}
	var members []keyValue
	index := map[string]int{}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, xerrors.Errorf("object key %v is not a string", keyTok)
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		// A repeated key keeps its first place and its last value, as in JavaScript.
		if i, ok := index[key]; ok {
			members[i].value = value
			continue
		}
		index[key] = len(members)
		members = append(members, keyValue{key: key, value: value})
	}
	return members, nil
}

var nonTagSlugRe = regexp.MustCompile(`[^a-z0-9]`)

// tagSlug is the engine's tagSlug: the tag lowercased, with everything but
// ASCII letters and digits removed.
func tagSlug(tag string) string {
	return nonTagSlugRe.ReplaceAllString(strings.ToLower(tag), "")
}

var (
	segmentSeparatorRe = regexp.MustCompile(`[^a-zA-Z0-9_]+`)
	indexFileRe        = regexp.MustCompile(`(?i)^(index|readme)\.md$`)
)

// slugSegment is the engine's slugSegment: runs of characters other than ASCII
// letters, digits and underscores become one hyphen, and one hyphen is trimmed
// from each end.
func slugSegment(segment string) string {
	s := segmentSeparatorRe.ReplaceAllString(strings.TrimSuffix(segment, ".md"), "-")
	s = strings.TrimPrefix(s, "-")
	s = strings.TrimSuffix(s, "-")
	if s == "" {
		return "page"
	}
	return s
}

// engineRoute is the route the engine serves a generated Markdown file at, as
// its mapMdPath gives it: every segment through slugSegment, and an index or
// README file at its directory's route.
func engineRoute(file string) string {
	parts := strings.Split(file, "/")
	base := parts[len(parts)-1]
	segments := make([]string, 0, len(parts))
	for _, dir := range parts[:len(parts)-1] {
		segments = append(segments, slugSegment(dir))
	}
	if !indexFileRe.MatchString(base) {
		segments = append(segments, slugSegment(base))
	}
	return strings.Join(segments, "/")
}

// githubSlugger is the github-slugger package's Slugger, which names the
// engine's operation pages.
type githubSlugger struct {
	occurrences map[string]int
}

func newGithubSlugger() *githubSlugger {
	return &githubSlugger{occurrences: map[string]int{}}
}

// slug returns the GitHub slug of value, with "-1", "-2" and so on appended
// when the slugger has already returned it.
func (s *githubSlugger) slug(value string) string {
	result := githubSlug(value)
	original := result
	for {
		if _, taken := s.occurrences[result]; !taken {
			break
		}
		s.occurrences[original]++
		result = original + "-" + strconv.Itoa(s.occurrences[original])
	}
	s.occurrences[result] = 0
	return result
}

// githubSlug lowercases value, removes punctuation and symbols, and turns each
// space into a hyphen. It keeps letters, marks, decimal digits, spaces,
// hyphens and underscores, which matches github-slugger exactly for ASCII.
func githubSlug(value string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(value) {
		switch {
		case r == ' ':
			_ = b.WriteByte('-')
		case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r):
			_, _ = b.WriteRune(r)
		}
	}
	return b.String()
}

// formatEndpoints prints endpoints the way the docs engine's api-routes script
// does: one "route<TAB>METHOD /path" line each, in document order.
func formatEndpoints(w io.Writer, endpoints []endpoint) error {
	for _, e := range endpoints {
		if _, err := fmt.Fprintf(w, "%s\t%s\n", e.route, e.operation()); err != nil {
			return err
		}
	}
	return nil
}
