package codersdk

import (
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/xerrors"
	"gopkg.in/yaml.v3"
)

// SkillNameRegex is the regular expression used to validate kebab-case skill names.
const SkillNameRegex = "^[a-z0-9]+(-[a-z0-9]+)*$"

// SkillNamePattern is the compiled pattern used to validate kebab-case skill names.
var SkillNamePattern = regexp.MustCompile(SkillNameRegex)

const (
	// MaxSkillContentBytes is the maximum size of a SKILL.md file. Larger
	// content is rejected for a skill that Coder stores, and a larger
	// workspace skill file is read only up to this size.
	MaxSkillContentBytes = 64 * 1024
	// MaxSkillNameBytes is the maximum name length of a skill that Coder
	// stores. Skill names are also used in URL paths.
	MaxSkillNameBytes = 256
	// MaxSkillDescriptionBytes is the maximum frontmatter description size of
	// a skill that Coder stores.
	MaxSkillDescriptionBytes = 4096
)

var (
	// ErrInvalidSkillName indicates that a skill name is missing, not valid
	// kebab-case, or exceeds the maximum length.
	ErrInvalidSkillName = xerrors.New("invalid skill name")
	// ErrSkillBodyRequired indicates that the skill has no body after frontmatter.
	ErrSkillBodyRequired = xerrors.New("skill body is required")
	// ErrSkillTooLarge indicates that the raw skill Markdown is too large.
	ErrSkillTooLarge = xerrors.New("skill is too large")
	// ErrSkillDescriptionTooLarge indicates that the description is too large.
	ErrSkillDescriptionTooLarge = xerrors.New("skill description is too large")
	// ErrSkillInvocationKeyInvalid indicates that the frontmatter spells
	// disable-model-invocation in a way that cannot be set to true or false.
	ErrSkillInvocationKeyInvalid = xerrors.New("invalid disable-model-invocation key")
	// ErrSkillFrontmatterNameRequired is returned by ParseSkillFrontmatter when
	// the frontmatter is missing a required name field.
	ErrSkillFrontmatterNameRequired = xerrors.New("frontmatter missing required 'name' field")
)

// ParsedSkillContent is the name, description, and body read from the
// content of a skill.
//
// @typescript-ignore ParsedSkillContent
type ParsedSkillContent struct {
	Name        string
	Description string
	// Body is the Markdown after the frontmatter, with HTML comments
	// stripped and surrounding whitespace trimmed.
	Body string
}

// ParseSkillContent parses the content of a skill and applies every rule
// that the server applies to the content of a create or update request. The
// server calls it for both, so a client can call it to learn whether the
// server it was built with accepts the content, and with which name and
// description. An error wraps ErrSkillTooLarge, ErrInvalidSkillName,
// ErrSkillDescriptionTooLarge, ErrSkillBodyRequired, or
// ErrSkillInvocationKeyInvalid when it comes from the rule of that name.
//
// The rules are those of ParseStoredSkillContent and one more: content is
// rejected when SkillContentWithModelInvocable cannot make it agree with
// either setting, so a later change to model_invocable never leaves the
// file saying the opposite.
func ParseSkillContent(content string) (ParsedSkillContent, error) {
	parsed, err := ParseStoredSkillContent(content)
	if err != nil {
		return ParsedSkillContent{}, err
	}
	for _, modelInvocable := range []bool{true, false} {
		if _, ok := SkillContentWithModelInvocable(content, modelInvocable); !ok {
			return ParsedSkillContent{}, xerrors.Errorf(
				"frontmatter key %q must be a top-level true or false: %w",
				disableModelInvocationKey,
				ErrSkillInvocationKeyInvalid,
			)
		}
	}
	return parsed, nil
}

// ParseStoredSkillContent parses the content of a skill that Coder already
// stores. It applies only the rules that every stored skill passed when it
// was uploaded, so a skill that is older than a rule still loads. A new
// rule belongs in ParseSkillContent.
//
// The content must not exceed MaxSkillContentBytes, frontmatter must contain
// a valid kebab-case name, the skill name must not exceed MaxSkillNameBytes,
// the description must not exceed MaxSkillDescriptionBytes, and the body
// after frontmatter must be non-empty.
func ParseStoredSkillContent(content string) (ParsedSkillContent, error) {
	if len(content) > MaxSkillContentBytes {
		return ParsedSkillContent{}, xerrors.Errorf(
			"got %d bytes, maximum is %d bytes: %w",
			len(content),
			MaxSkillContentBytes,
			ErrSkillTooLarge,
		)
	}

	name, description, body, err := ParseSkillFrontmatter(content)
	if err != nil {
		if xerrors.Is(err, ErrSkillFrontmatterNameRequired) {
			return ParsedSkillContent{}, xerrors.Errorf("frontmatter must contain a 'name' field: %w", ErrInvalidSkillName)
		}
		return ParsedSkillContent{}, xerrors.Errorf("parse skill frontmatter: %w", err)
	}
	if !SkillNamePattern.MatchString(name) {
		return ParsedSkillContent{}, xerrors.Errorf(
			"%q must match %s: %w",
			name,
			SkillNameRegex,
			ErrInvalidSkillName,
		)
	}
	nameBytes := len(name)
	if nameBytes > MaxSkillNameBytes {
		return ParsedSkillContent{}, xerrors.Errorf(
			"%q is %d bytes, maximum is %d bytes: %w",
			name,
			nameBytes,
			MaxSkillNameBytes,
			ErrInvalidSkillName,
		)
	}
	descriptionBytes := len(description)
	if descriptionBytes > MaxSkillDescriptionBytes {
		return ParsedSkillContent{}, xerrors.Errorf(
			"got %d bytes, maximum is %d bytes: %w",
			descriptionBytes,
			MaxSkillDescriptionBytes,
			ErrSkillDescriptionTooLarge,
		)
	}
	if strings.TrimSpace(body) == "" {
		return ParsedSkillContent{}, xerrors.Errorf(
			"skill %q has no content after frontmatter: %w",
			name,
			ErrSkillBodyRequired,
		)
	}

	return ParsedSkillContent{
		Name:        name,
		Description: description,
		Body:        body,
	}, nil
}

// markdownCommentRe strips HTML comments from skill file bodies so
// they don't leak into the LLM prompt.
var markdownCommentRe = regexp.MustCompile(`<!--[\s\S]*?-->`)

func frontmatterStringField(frontmatter map[string]any, key string) (string, bool, error) {
	value, ok := frontmatter[key]
	if !ok {
		return "", false, nil
	}
	stringValue, ok := value.(string)
	if !ok {
		return "", true, xerrors.Errorf("frontmatter field %q must be a string", key)
	}
	return strings.TrimRight(stringValue, "\r\n"), true, nil
}

// ParseSkillFrontmatter extracts name, description, and the
// remaining body from a skill meta file. The expected format is
// YAML frontmatter delimited by "---" lines:
//
//	---
//	name: my-skill
//	description: Does a thing
//	---
//	Body text here...
func ParseSkillFrontmatter(content string) (name, description, body string, err error) {
	frontmatter, body, err := splitSkillFrontmatter(content)
	if err != nil {
		return "", "", "", err
	}

	name, ok, err := frontmatterStringField(frontmatter, "name")
	if err != nil {
		return "", "", "", xerrors.Errorf("%w: %v", ErrSkillFrontmatterNameRequired, err)
	}
	if !ok || name == "" {
		return "", "", "", xerrors.Errorf("%w", ErrSkillFrontmatterNameRequired)
	}
	description, _, err = frontmatterStringField(frontmatter, "description")
	if err != nil {
		return "", "", "", err
	}

	return name, description, body, nil
}

// disableModelInvocationKey is the SKILL.md frontmatter key that Claude Code,
// Cursor, and VS Code use to mark a skill that only users may invoke.
const disableModelInvocationKey = "disable-model-invocation"

// SkillDisablesModelInvocation reports whether a skill meta file's
// frontmatter sets disable-model-invocation to the YAML boolean true.
// Agents must not discover or load such a skill on their own; only a
// person can invoke it. Any other value, and content whose frontmatter
// does not parse, leaves the skill model-invocable.
func SkillDisablesModelInvocation(content string) bool {
	disabled, _ := SkillDisableModelInvocationValue(content)
	return disabled
}

// SkillDisableModelInvocationValue returns the value of
// disable-model-invocation in a skill meta file's frontmatter. ok is false
// when the key is absent or is not a YAML boolean, and when the frontmatter
// does not parse. Stored skills use ok to tell false, which turns automatic
// use back on, from a file that says nothing.
func SkillDisableModelInvocationValue(content string) (disabled, ok bool) {
	frontmatter, _, err := splitSkillFrontmatter(content)
	if err != nil {
		return false, false
	}
	disabled, ok = frontmatter[disableModelInvocationKey].(bool)
	return disabled, ok
}

// splitSkillFrontmatter decodes the YAML frontmatter of a skill meta file
// and returns it with the body that follows, with HTML comments stripped
// and surrounding whitespace trimmed.
func splitSkillFrontmatter(content string) (frontmatter map[string]any, body string, err error) {
	content = strings.TrimPrefix(content, "\xef\xbb\xbf")
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return nil, "", xerrors.New(
			"missing opening frontmatter delimiter",
		)
	}

	closingIdx := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			closingIdx = i
			break
		}
	}
	if closingIdx < 0 {
		return nil, "", xerrors.New(
			"missing closing frontmatter delimiter",
		)
	}

	frontmatterContent := strings.Join(lines[1:closingIdx], "\n")
	if err := yaml.Unmarshal([]byte(frontmatterContent), &frontmatter); err != nil {
		return nil, "", xerrors.Errorf("parse frontmatter YAML: %w", err)
	}

	// Everything after the closing delimiter is the body.
	body = strings.Join(lines[closingIdx+1:], "\n")
	body = markdownCommentRe.ReplaceAllString(body, "")
	body = strings.TrimSpace(body)

	return frontmatter, body, nil
}

// SkillContentWithModelInvocable returns raw skill Markdown whose frontmatter
// agrees with modelInvocable: disable-model-invocation reads as true exactly
// when modelInvocable is false. SkillDisableModelInvocationValue is the only
// judge of what a file says, so a stored skill and a workspace skill read
// the same file the same way.
//
// Stored skills keep the setting in their model_invocable column and the
// file as uploaded, so this runs on the file that leaves the server. Content
// that already agrees is returned unchanged. Otherwise the value of an
// existing top-level key is replaced, or the key is added before the first
// one, and every other byte is kept. ok is false, and content is raw, when
// no such edit leaves the other frontmatter fields as they were.
func SkillContentWithModelInvocable(raw string, modelInvocable bool) (content string, ok bool) {
	disable := !modelInvocable
	if disabled, _ := SkillDisableModelInvocationValue(raw); disabled == disable {
		return raw, true
	}

	start, end, ok := frontmatterSpan(raw)
	if !ok {
		return raw, false
	}
	frontmatter := raw[start:end]
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(frontmatter), &doc); err != nil {
		return raw, false
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return raw, false
	}
	mapping := doc.Content[0]
	if mapping.Kind != yaml.MappingNode || len(mapping.Content) == 0 {
		return raw, false
	}

	value := strconv.FormatBool(disable)
	var edited string
	if node := mappingValue(mapping, disableModelInvocationKey); node != nil {
		edited, ok = replaceScalar(frontmatter, node, value)
	} else {
		newline := "\n"
		if strings.HasSuffix(raw[:start], "\r\n") {
			newline = "\r\n"
		}
		edited, ok = insertFirstEntry(frontmatter, mapping, disableModelInvocationKey+": "+value, newline)
	}
	// The edit goes by the position YAML reported for a node, so check the
	// result instead of trusting the position: the other fields must decode
	// as before, and the file must now say what was asked.
	if !ok || !sameFieldsExcept(frontmatter, edited, disableModelInvocationKey) {
		return raw, false
	}
	content = raw[:start] + edited + raw[end:]
	if disabled, _ := SkillDisableModelInvocationValue(content); disabled != disable {
		return raw, false
	}
	return content, true
}

// frontmatterSpan returns the byte range of the YAML between the frontmatter
// delimiters of raw skill Markdown. It finds the delimiters the way
// ParseSkillFrontmatter does.
func frontmatterSpan(raw string) (start, end int, ok bool) {
	offset := len(raw) - len(strings.TrimPrefix(raw, "\xef\xbb\xbf"))
	// SplitAfter keeps each line's newline, so line lengths add up to byte
	// offsets in raw.
	lines := strings.SplitAfter(raw[offset:], "\n")
	if strings.TrimSpace(lines[0]) != "---" {
		return 0, 0, false
	}
	offset += len(lines[0])
	start = offset
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "---" {
			return start, offset, true
		}
		offset += len(line)
	}
	return 0, 0, false
}

// mappingValue returns the value node of key in a YAML mapping node, or nil
// when the mapping does not spell the key out.
func mappingValue(mapping *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if k := mapping.Content[i]; k.Kind == yaml.ScalarNode && k.Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

// replaceScalar replaces the source text of a scalar node in text with value.
// It handles a plain or quoted scalar on one line without escapes. ok is
// false for any other spelling, such as an empty or tagged value.
func replaceScalar(text string, node *yaml.Node, value string) (edited string, ok bool) {
	if node.Kind != yaml.ScalarNode || node.Value == "" {
		return "", false
	}
	offset, ok := yamlOffset(text, node.Line, node.Column)
	if !ok {
		return "", false
	}
	for _, quote := range []string{"", `"`, "'"} {
		if old := quote + node.Value + quote; strings.HasPrefix(text[offset:], old) {
			return text[:offset] + value + text[offset+len(old):], true
		}
	}
	return "", false
}

// insertFirstEntry adds entry in front of the first key of the top-level
// mapping in text. In a block mapping the entry takes its own line with the
// first key's indentation. In a flow mapping, such as {name: x}, it goes
// inside the braces.
func insertFirstEntry(text string, mapping *yaml.Node, entry, newline string) (edited string, ok bool) {
	first := mapping.Content[0]
	offset, ok := yamlOffset(text, first.Line, first.Column)
	if !ok {
		return "", false
	}
	if mapping.Style&yaml.FlowStyle != 0 {
		return text[:offset] + entry + ", " + text[offset:], true
	}
	indent := text[len(strings.TrimRight(text[:offset], " ")):offset]
	return text[:offset] + entry + newline + indent + text[offset:], true
}

// yamlOffset returns the byte offset in text of a yaml.Node position: a
// 1-based line and a 1-based column counted in characters. Lines end where
// the YAML scanner ends them, which includes a lone carriage return and the
// Unicode line breaks NEL, LS, and PS, so splitting on "\n" is not enough.
func yamlOffset(text string, line, column int) (offset int, ok bool) {
	atLine, atColumn := 1, 1
	for offset < len(text) {
		if atLine == line && atColumn == column {
			return offset, true
		}
		r, size := utf8.DecodeRuneInString(text[offset:])
		if r == '\r' && strings.HasPrefix(text[offset+size:], "\n") {
			size++
		}
		switch r {
		case '\n', '\r', '\u0085', '\u2028', '\u2029':
			atLine, atColumn = atLine+1, 1
		default:
			atColumn++
		}
		offset += size
	}
	return offset, atLine == line && atColumn == column
}

// sameFieldsExcept reports whether two frontmatter texts decode to the same
// YAML mapping once key is set aside.
func sameFieldsExcept(original, edited, key string) bool {
	var want, got map[string]any
	if err := yaml.Unmarshal([]byte(original), &want); err != nil {
		return false
	}
	if err := yaml.Unmarshal([]byte(edited), &got); err != nil {
		return false
	}
	delete(want, key)
	delete(got, key)
	return reflect.DeepEqual(want, got)
}
