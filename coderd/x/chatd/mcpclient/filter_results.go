package mcpclient

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/xerrors"
)

const (
	selectFieldsParam = "select_fields"
	whereParam        = "where"
	sumFieldsParam    = "sum_fields"
	countByParam      = "count_by"
)

// ResultFilterer is an MCP tool that can return only the rows and fields the
// model asks for, or their totals, instead of the full result.
type ResultFilterer interface {
	// CanFilterResults reports whether the tool can offer it: the server marks
	// the tool as read-only and it has no arguments with the same names.
	CanFilterResults() bool
	// FilterResults adds the optional filter arguments, which are not sent to
	// the server. Call it before the tool is described to the model.
	FilterResults()
}

var filterParams = map[string]any{
	// The page hint makes GPT calls cost more, but without it smaller models
	// often take one default page for the whole list and answer wrongly.
	selectFieldsParam: map[string]any{
		"type":        "array",
		"items":       map[string]any{"type": "string"},
		"description": `Optional. Return only these fields of the result, or of each list item, such as ["filename", "user.login"]. Name only what you need: large results are costly. If a field does not exist, the result lists the ones that do. Filtered results are small, so also ask for the largest page the tool allows and fetch every page you need. Longer lists come with exact row counts and sums: use them instead of counting rows or adding up values yourself.`,
	},
	whereParam: map[string]any{
		"type":                 "object",
		"additionalProperties": map[string]any{"type": "string"},
		"description":          `Optional. Keep only the list items whose fields match these regular expressions, such as {"status": "^added$", "filename": "_test\\.go$"}. All must match. Also applies to count_by and sum_fields.`,
	},
	sumFieldsParam: map[string]any{
		"type":        "array",
		"items":       map[string]any{"type": "string"},
		"description": `Optional. Return the sums of these number fields, such as ["additions"], over the matching list items. Use this instead of adding up values yourself. Without select_fields, only the sums are returned. Sums cover the returned page only.`,
	},
	countByParam: map[string]any{
		"type":        "string",
		"description": "Optional. When you need only totals, name a field of the returned list items, such as state or user.login, to get exact counts per value instead of the items. Counts cover the returned page only.",
	},
}

func canAddFilterParams(parameters map[string]any) bool {
	for name := range filterParams {
		if _, ok := parameters[name]; ok {
			return false
		}
	}
	return true
}

func withFilterParams(parameters map[string]any) map[string]any {
	added := maps.Clone(filterParams)
	maps.Copy(added, parameters)
	return added
}

// resultFilter holds the filter arguments of one tool call.
type resultFilter struct {
	fields  []string
	where   map[string]string
	sums    []string
	countBy string
}

// takeResultFilter removes the filter arguments from args.
func takeResultFilter(args map[string]any) resultFilter {
	names := func(param string) []string {
		var names []string
		values, _ := args[param].([]any)
		for _, value := range values {
			if name, ok := value.(string); ok && name != "" {
				names = append(names, name)
			}
		}
		return names
	}
	filter := resultFilter{fields: names(selectFieldsParam), sums: names(sumFieldsParam), where: map[string]string{}}
	filter.countBy, _ = args[countByParam].(string)
	where, _ := args[whereParam].(map[string]any)
	for field, pattern := range where {
		filter.where[field] = fmt.Sprint(pattern)
	}
	for param := range filterParams {
		delete(args, param)
	}
	return filter
}

// apply returns content unchanged when it is not a single JSON value, when the
// filter is ambiguous, or when only selecting fields does not make it smaller.
func (f resultFilter) apply(content string) string {
	if f.countBy == "" && len(f.fields)+len(f.where)+len(f.sums) == 0 {
		return content
	}
	var root any
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.UseNumber() // Keep large IDs exact.
	if !json.Valid([]byte(content)) || decoder.Decode(&root) != nil {
		return content
	}
	filtered := f.filter(root)
	if filtered == nil {
		return content
	}
	data, err := json.Marshal(filtered)
	if err != nil || (len(data) >= len(content) && len(f.where)+len(f.sums) == 0) {
		return content
	}
	return string(data)
}

// filter returns the filtered result, or nil when it cannot tell which rows the
// filter is about. Fields are looked up before rows are removed, so a filter
// that matches no row is not mistaken for one with unknown fields.
func (f resultFilter) filter(root any) any {
	page, isObject := root.(map[string]any)
	if !isObject {
		page = map[string]any{"items": root}
	}
	list, unknown, ok := f.resolveRows(page)
	if !ok {
		return nil
	}
	if len(unknown) > 0 {
		return unknownFields(root, unknown)
	}

	notes := map[string]any{}
	kept := maps.Clone(page)
	if items, isList := root.([]any); isList && len(items) >= minTotalRows && len(items)%10 == 0 {
		notes["more_pages"] = fmt.Sprintf("This page has exactly %d rows, so there may be more. Get the next page, with the same page size, before you answer about the whole list.", len(items))
	}
	rows, _ := page[list].([]any)
	if len(f.where) > 0 {
		matched, err := matchingRows(rows, f.where)
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		notes["matched_on_this_page"] = fmt.Sprintf("%d of %d", len(matched), len(rows))
		rows = matched
		kept[list] = rows
	}
	if len(f.sums) > 0 {
		sums := map[string]any{}
		for _, field := range f.sums {
			if sum, ok := sumField(rows, field); ok {
				sums[field] = sum
			}
		}
		notes["sums_on_this_page"] = sums
	}

	switch {
	case f.countBy != "":
		counts := countValues(rows, f.countBy)
		if counts == nil {
			return nil
		}
		kept[list] = map[string]any{"rows_on_this_page": len(rows), countByParam: f.countBy, "counts": counts}
	case len(f.fields) > 0:
		var wanted fieldTree
		wanted, unknown = wantedFields(page, f.fields)
		kept = wanted.pickObject(kept)
		f.addTotals(notes, page, list, rows)
	case len(f.sums) > 0:
		delete(kept, list)
	}

	var out any = kept
	if !isObject && len(notes) == 0 && f.countBy == "" {
		out = kept["items"]
	}
	if len(unknown) > 0 {
		missing := unknownFields(root, unknown)
		if len(kept) > 0 {
			missing["result"] = out
		}
		maps.Copy(missing, notes)
		return missing
	}
	maps.Copy(kept, notes)
	return out
}

// resolveRows finds the one list that has the fields of where, sum_fields and
// count_by, and makes those fields relative to its items. It reports false when
// there is no such list.
func (f *resultFilter) resolveRows(page map[string]any) (list string, unknown []string, ok bool) {
	empty := true
	for _, value := range page {
		rows, _ := value.([]any)
		empty = empty && len(rows) == 0
	}
	ok = true
	resolve := func(field string) string {
		keys, field := listsWithField(page, field)
		switch {
		case len(keys) == 0:
			unknown = append(unknown, field)
			ok = ok && !empty
		case len(keys) > 1 || (list != "" && list != keys[0]):
			ok = false
		default:
			list = keys[0]
		}
		return field
	}

	where := map[string]string{}
	for _, field := range slices.Sorted(maps.Keys(f.where)) {
		where[resolve(field)] = f.where[field]
	}
	f.where = where
	f.sums = slices.Clone(f.sums)
	for i, field := range f.sums {
		f.sums[i] = resolve(field)
	}
	if f.countBy != "" {
		f.countBy = resolve(f.countBy)
	}
	return list, unknown, ok
}

const (
	// minTotalRows is the list length from which models miscount rows.
	minTotalRows = 10
	// maxTotalValues skips fields such as file names, whose counts say nothing.
	maxTotalValues = 10
)

// addTotals adds the number of rows, and the sum or the counts per value of
// each selected field. Models that get only the rows often count them wrongly.
func (f resultFilter) addTotals(notes, page map[string]any, list string, rows []any) {
	var fields []string
	for _, field := range f.fields {
		keys, field := listsWithField(page, field)
		if len(keys) == 0 {
			continue
		}
		if len(keys) > 1 || (list != "" && list != keys[0]) {
			return
		}
		list = keys[0]
		fields = append(fields, field)
	}
	if len(f.where) == 0 {
		rows, _ = page[list].([]any)
	}
	if len(rows) < minTotalRows {
		return
	}

	sums, _ := notes["sums_on_this_page"].(map[string]any)
	if sums == nil {
		sums = map[string]any{}
	}
	counts := map[string]any{}
	for _, field := range fields {
		first := slices.IndexFunc(rows, func(row any) bool { return valueAt(row, field) != nil })
		if first < 0 {
			continue // Missing, or inside a nested list.
		}
		if _, isNumber := valueAt(rows[first], field).(json.Number); isNumber {
			if !isIdentifier(field) {
				if sum, ok := sumField(rows, field); ok {
					sums[field] = sum
				}
			}
			continue
		}
		if values := countValues(rows, field); len(values) > 0 && len(values) <= maxTotalValues && len(values) < len(rows) {
			counts[field] = values
		}
	}
	notes["rows_on_this_page"] = len(rows)
	if len(sums) > 0 {
		notes["sums_on_this_page"] = sums
	}
	if len(counts) > 0 {
		notes["counts_on_this_page"] = counts
	}
}

// isIdentifier reports whether a number field names a row, so that its sum has
// no meaning.
func isIdentifier(field string) bool {
	name := field[strings.LastIndex(field, ".")+1:]
	return name == "id" || name == "number" || strings.HasSuffix(name, "_id")
}

// matchingRows returns the rows whose fields match all patterns. Go's regular
// expressions run in linear time, so a pattern from the model cannot stall.
func matchingRows(rows []any, where map[string]string) ([]any, error) {
	type clause struct {
		path    []string
		pattern *regexp.Regexp
	}
	clauses := make([]clause, 0, len(where))
	for field, pattern := range where {
		compiled, err := regexp.Compile(pattern)
		if err != nil {
			return nil, xerrors.Errorf("%s.%s: %w", whereParam, field, err)
		}
		clauses = append(clauses, clause{path: strings.Split(field, "."), pattern: compiled})
	}
	matched := []any{}
	for _, row := range rows {
		if !slices.ContainsFunc(clauses, func(c clause) bool { return !matches(row, c.path, c.pattern) }) {
			matched = append(matched, row)
		}
	}
	return matched, nil
}

// matches reports whether the scalar at path matches. In a nested list, one
// matching item is enough. A missing or null field never matches.
func matches(value any, path []string, pattern *regexp.Regexp) bool {
	switch value := value.(type) {
	case nil:
		return false
	case []any:
		return slices.ContainsFunc(value, func(item any) bool { return matches(item, path, pattern) })
	case map[string]any:
		return len(path) > 0 && matches(value[path[0]], path[1:], pattern)
	default:
		return len(path) == 0 && pattern.MatchString(fmt.Sprint(value))
	}
}

// sumField adds up field across rows. Rows without it count as zero; returns
// false when any value is not a number.
func sumField(rows []any, field string) (any, bool) {
	integers, floats, isFloat := new(big.Int), 0.0, false
	for _, row := range rows {
		value := valueAt(row, field)
		if value == nil {
			continue
		}
		number, ok := value.(json.Number)
		if !ok {
			return nil, false
		}
		if integer, err := number.Int64(); err == nil {
			integers.Add(integers, big.NewInt(integer))
			continue
		}
		float, err := number.Float64()
		if err != nil {
			return nil, false
		}
		floats += float
		isFloat = true
	}
	if isFloat {
		whole, _ := new(big.Float).SetInt(integers).Float64()
		return whole + floats, true
	}
	return integers, true
}

// countValues returns the number of rows per value of the field. Rows without
// it count as null, so counts always add up to the number of rows. It returns
// nil when a value is not a scalar.
func countValues(rows []any, field string) map[string]int {
	counts := map[string]int{}
	for _, row := range rows {
		value := valueAt(row, field)
		switch value.(type) {
		case map[string]any, []any:
			return nil
		case nil:
			value = "null"
		}
		counts[fmt.Sprint(value)]++
	}
	return counts
}

// valueAt returns the value of a field of row, or nil when it is missing.
func valueAt(row any, field string) any {
	for name := range strings.SplitSeq(field, ".") {
		object, _ := row.(map[string]any)
		row = object[name]
	}
	return row
}

// wantedFields resolves the named fields. A field is looked up in the result
// itself first and then in the items of its lists. The other values next to a
// matching list, such as the total or the next page's cursor, are kept.
func wantedFields(page map[string]any, fields []string) (wanted fieldTree, unknown []string) {
	wanted = fieldTree{}
	for _, field := range fields {
		path := strings.Split(field, ".")
		if hasPath(page, path) {
			wanted.add(path)
			continue
		}
		keys := listsWith(page, path)
		if len(keys) == 0 {
			unknown = append(unknown, field)
			continue
		}
		for _, key := range keys {
			wanted.add(append([]string{key}, path...))
		}
		for key, value := range page {
			if _, isList := value.([]any); !isList {
				wanted.add([]string{key})
			}
		}
	}
	return wanted, unknown
}

func unknownFields(root any, fields []string) map[string]any {
	return map[string]any{"unknown_fields": fields, "available_fields": fieldNames(root)}
}

// listsWithField returns the keys of the lists with an item that has field, and
// field relative to those items, so items.state and state both work.
func listsWithField(page map[string]any, field string) (keys []string, itemField string) {
	if key, rest, found := strings.Cut(field, "."); found {
		if rows, isList := page[key].([]any); isList && hasPath(rows, strings.Split(rest, ".")) {
			return []string{key}, rest
		}
	}
	return listsWith(page, strings.Split(field, ".")), field
}

// listsWith returns the keys of the lists in page with an item that has path.
func listsWith(page map[string]any, path []string) []string {
	var keys []string
	for key, value := range page {
		if list, ok := value.([]any); ok && hasPath(list, path) {
			keys = append(keys, key)
		}
	}
	return keys
}

// hasPath reports whether value, or an item when it is a list, has path. The
// fields of a null object count as present.
func hasPath(value any, path []string) bool {
	if list, ok := value.([]any); ok {
		return slices.ContainsFunc(list, func(item any) bool { return item != nil && hasPath(item, path) })
	}
	if len(path) == 0 || value == nil {
		return true
	}
	object, _ := value.(map[string]any)
	next, ok := object[path[0]]
	return ok && (len(path) == 1 || hasPath(next, path[1:]))
}

// fieldTree holds the wanted fields by name. An empty tree wants everything.
type fieldTree map[string]fieldTree

func (t fieldTree) add(path []string) {
	for i, name := range path {
		next, ok := t[name]
		if ok && len(next) == 0 {
			return // The whole field is already wanted.
		}
		if !ok || i == len(path)-1 {
			next = fieldTree{}
			t[name] = next
		}
		t = next
	}
}

func (t fieldTree) pickObject(value map[string]any) map[string]any {
	picked := map[string]any{}
	for name, sub := range t {
		if v, ok := value[name]; ok {
			picked[name] = sub.pick(v)
		}
	}
	return picked
}

func (t fieldTree) pick(value any) any {
	if len(t) == 0 {
		return value
	}
	switch value := value.(type) {
	case []any:
		items := make([]any, 0, len(value))
		for _, item := range value {
			items = append(items, t.pick(item))
		}
		return items
	case map[string]any:
		return t.pickObject(value)
	default:
		return nil
	}
}

// maxFieldDepth keeps the list of available fields short: it covers a field of
// an object in a list item, such as items.user.login.
const maxFieldDepth = 3

// fieldNames returns the paths that exist in value, sorted.
func fieldNames(value any) []string {
	names := map[string]struct{}{}
	var walk func(value any, path []string)
	walk = func(value any, path []string) {
		switch value := value.(type) {
		case []any:
			for _, item := range value {
				walk(item, path)
			}
		case map[string]any:
			if len(path) == maxFieldDepth {
				break
			}
			for name, v := range value {
				walk(v, append(slices.Clone(path), name))
			}
			return
		}
		if len(path) > 0 {
			names[strings.Join(path, ".")] = struct{}{}
		}
	}
	walk(value, nil)
	return slices.Sorted(maps.Keys(names))
}
