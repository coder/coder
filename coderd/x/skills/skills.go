package skills

import (
	"maps"
	"slices"
	"strings"

	"golang.org/x/xerrors"
)

// MaxPersonalSkillsPerUser is the maximum number of personal skills a user may
// create.
const MaxPersonalSkillsPerUser = 100

// Source identifies where a skill came from.
type Source string

const (
	// SourcePersonal identifies a user-owned, DB-backed skill.
	SourcePersonal Source = "personal"
	// SourceOrganization identifies an organization-owned, DB-backed skill.
	SourceOrganization Source = "org"
	// SourceProject identifies a chat-project-owned, DB-backed skill.
	SourceProject Source = "project"
	// SourceWorkspace identifies a filesystem-discovered workspace skill.
	SourceWorkspace Source = "workspace"
)

var (
	// ErrSkillNotFound indicates that a skill lookup did not match any alias.
	ErrSkillNotFound = xerrors.New("skill not found")
	// ErrSkillAmbiguous indicates that a skill lookup matched multiple sources.
	ErrSkillAmbiguous = xerrors.New("skill lookup is ambiguous")
)

// Skill is the source-aware metadata needed to list and resolve a skill.
type Skill struct {
	Name        string
	Description string
	Source      Source
}

// ParsedSkill is a parsed skill with the Markdown body after frontmatter.
// Body has HTML comments stripped and surrounding whitespace trimmed.
type ParsedSkill struct {
	Skill
	Body string
}

// ResolvedSkill is a skill with the alias exposed to chat tools.
type ResolvedSkill struct {
	Skill
	Alias string
}

// SourceSkills holds the skills found in one source.
type SourceSkills struct {
	Source Source
	Skills []Skill
}

// MergeSkills combines skills from several sources into a deterministic list
// with aliases for chat tool display and lookup. Skills are sorted by name,
// then by the order of sources as passed. A name found in more than one source
// gets a qualified alias in every source that has it, so no source overrides
// another; a name found in one source keeps its bare alias. Skill names must
// already be valid kebab-case names because qualified aliases use / as a
// separator. If a source contains duplicate names, the first skill for that
// source wins.
func MergeSkills(sourceSkills ...SourceSkills) []ResolvedSkill {
	sources := make([]map[string]Skill, 0, len(sourceSkills))
	for _, source := range sourceSkills {
		sources = append(sources, skillsByName(source.Skills, source.Source))
	}

	names := make(map[string]struct{})
	for _, byName := range sources {
		for name := range byName {
			names[name] = struct{}{}
		}
	}

	resolved := make([]ResolvedSkill, 0, len(names))
	for _, name := range slices.Sorted(maps.Keys(names)) {
		var matches []Skill
		for _, byName := range sources {
			if skill, ok := byName[name]; ok {
				matches = append(matches, skill)
			}
		}
		for _, skill := range matches {
			alias := name
			if len(matches) > 1 {
				alias = QualifiedAlias(skill.Source, name)
			}
			resolved = append(resolved, ResolvedSkill{Skill: skill, Alias: alias})
		}
	}
	return resolved
}

// Lookup finds a resolved skill by bare alias or qualified source alias. It
// returns ErrSkillNotFound if no alias matches, or ErrSkillAmbiguous if a bare
// name matches skills from multiple sources.
func Lookup(resolved []ResolvedSkill, lookup string) (ResolvedSkill, error) {
	var (
		bareNameMatch ResolvedSkill
		matches       []string
	)
	for _, skill := range resolved {
		qualifiedAlias := QualifiedAlias(skill.Source, skill.Name)
		if lookup == skill.Alias || lookup == qualifiedAlias {
			return skill, nil
		}
		if lookup == skill.Name {
			bareNameMatch = skill
			matches = append(matches, qualifiedAlias)
		}
	}
	switch len(matches) {
	case 0:
		return ResolvedSkill{}, xerrors.Errorf("%q: %w", lookup, ErrSkillNotFound)
	case 1:
		return bareNameMatch, nil
	default:
		return ResolvedSkill{}, xerrors.Errorf(
			"%q matches %s: %w",
			lookup,
			strings.Join(matches, ", "),
			ErrSkillAmbiguous,
		)
	}
}

// QualifiedAlias returns the stable source-qualified alias for a skill name.
func QualifiedAlias(source Source, name string) string {
	return string(source) + "/" + name
}

func skillsByName(skills []Skill, source Source) map[string]Skill {
	byName := make(map[string]Skill, len(skills))
	for _, skill := range skills {
		if _, ok := byName[skill.Name]; ok {
			continue
		}
		skill.Source = source
		byName[skill.Name] = skill
	}
	return byName
}
