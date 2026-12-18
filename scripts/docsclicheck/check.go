package main

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/coder/serpent"
)

// ignoreMarker anywhere on a line skips that line. offMarker and onMarker,
// each on its own line, skip everything between them, such as a table of
// removed commands.
const (
	ignoreMarker = "<!-- docsclicheck: ignore -->"
	offMarker    = "<!-- docsclicheck: off -->"
	onMarker     = "<!-- docsclicheck: on -->"
)

// entrypoints are commands that the coder binary runs outside the command
// tree. Git runs gitaskpass through GIT_ASKPASS (cli/root.go).
var entrypoints = []string{"gitaskpass"}

type problem struct {
	file string
	line int
	msg  string
	text string
}

// node is one command in the CLI tree, with its subcommands by name and alias.
type node struct {
	name      string
	parent    *node
	children  map[string]*node
	flags     map[string]bool
	takesArgs bool
}

func newTree(c *serpent.Command) *node {
	n := buildNode(c, nil)
	for _, e := range entrypoints {
		n.children[e] = &node{name: e, parent: n, children: map[string]*node{}, flags: map[string]bool{}, takesArgs: true}
	}
	return n
}

func buildNode(c *serpent.Command, parent *node) *node {
	n := &node{
		name:      c.Name(),
		parent:    parent,
		children:  map[string]*node{},
		flags:     map[string]bool{"--help": true},
		takesArgs: takesArgs(c.Use),
	}
	for _, o := range c.Options {
		if o.Flag != "" {
			n.flags["--"+o.Flag] = true
		}
	}
	for _, child := range c.Children {
		cn := buildNode(child, n)
		n.children[child.Name()] = cn
		for _, a := range child.Aliases {
			n.children[a] = cn
		}
	}
	return n
}

// hasFlag reports whether the command or one of its parents defines the flag.
func (n *node) hasFlag(f string) bool {
	for m := n; m != nil; m = m.parent {
		if m.flags[f] {
			return true
		}
	}
	return false
}

func (n *node) path() string {
	if n.parent == nil {
		return "coder"
	}
	return n.parent.path() + " " + n.name
}

var (
	inlineRe  = regexp.MustCompile("`(coder [^`]+)`")
	shellCmd  = regexp.MustCompile(`^\s*(?:sudo\s+)?(coder\s.*)$`)
	promptCmd = regexp.MustCompile(`^\s*\$\s+(?:sudo\s+)?(coder\s.*)$`)
	wordRe    = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	flagRe    = regexp.MustCompile(`^--[a-z0-9][a-z0-9-]*$`)
	// shellLangs are fence languages whose lines are commands. Lines in a
	// console fence count only after a "$ " prompt.
	shellLangs = map[string]bool{"": true, "sh": true, "shell": true, "bash": true, "zsh": true, "ps1": true, "powershell": true, "pwsh": true}
)

// checkMarkdown returns every coder command in the Markdown that doesn't
// match the CLI. It checks inline code that starts with "coder " and
// commands in shell code blocks, including continuation lines.
func checkMarkdown(tree *node, text string) []problem {
	var (
		problems  []problem
		inFence   bool
		fenceLang string
		off       bool
		cont      *node
	)
	for i, line := range strings.Split(text, "\n") {
		lineNo := i + 1
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			fenceLang = strings.ToLower(strings.TrimSpace(strings.TrimLeft(trimmed, "`")))
			cont = nil
			continue
		}
		switch {
		case trimmed == offMarker:
			off = true
			continue
		case trimmed == onMarker:
			off = false
			continue
		case off, strings.Contains(line, ignoreMarker):
			cont = nil
			continue
		}
		add := func(msg string) {
			problems = append(problems, problem{line: lineNo, msg: msg, text: trimmed})
		}
		if !inFence {
			for _, m := range inlineRe.FindAllStringSubmatch(line, -1) {
				if _, msgs := checkCommand(tree, m[1]); len(msgs) > 0 {
					for _, msg := range msgs {
						add(msg)
					}
				}
			}
			continue
		}
		if cont != nil {
			for _, msg := range checkFlags(cont, strings.Fields(cutCommand(line))) {
				add(msg)
			}
			if !strings.HasSuffix(trimmed, "\\") {
				cont = nil
			}
			continue
		}
		var m []string
		switch {
		case fenceLang == "console":
			m = promptCmd.FindStringSubmatch(line)
		case shellLangs[fenceLang]:
			m = shellCmd.FindStringSubmatch(line)
		}
		if m == nil {
			continue
		}
		n, msgs := checkCommand(tree, m[1])
		for _, msg := range msgs {
			add(msg)
		}
		if n != nil && strings.HasSuffix(trimmed, "\\") {
			cont = n
		}
	}
	return problems
}

// cutCommand drops everything after a pipe, a command separator or a comment.
func cutCommand(s string) string {
	for _, sep := range []string{"|", "&&", ";", " #", ">"} {
		if i := strings.Index(s, sep); i >= 0 {
			s = s[:i]
		}
	}
	return s
}

// checkCommand resolves a command line that starts with "coder " and returns
// the command it names and any problems with its subcommands or flags.
func checkCommand(tree *node, s string) (*node, []string) {
	tokens := strings.Fields(cutCommand(s))
	if len(tokens) < 2 {
		return nil, nil
	}
	n := tree
	rest := tokens[1:]
	for len(rest) > 0 && wordRe.MatchString(rest[0]) {
		child, ok := n.children[rest[0]]
		if !ok {
			if n == tree || (len(n.children) > 0 && !n.takesArgs) {
				return nil, []string{fmt.Sprintf("%q has no subcommand %q", n.path(), rest[0])}
			}
			break
		}
		n = child
		rest = rest[1:]
	}
	return n, checkFlags(n, rest)
}

// checkFlags reports long flags that the command and its parents don't define.
// It stops at "--", after which arguments belong to another program.
func checkFlags(n *node, tokens []string) []string {
	var msgs []string
	for _, t := range tokens {
		if t == "--" {
			break
		}
		name, _, _ := strings.Cut(t, "=")
		if flagRe.MatchString(name) && !n.hasFlag(name) {
			msgs = append(msgs, fmt.Sprintf("%q has no flag %s", n.path(), name))
		}
	}
	return msgs
}

// takesArgs reports whether a command's usage line has positional arguments.
// Placeholders for subcommands and flags, such as "sharing [subcommand]",
// don't count.
func takesArgs(use string) bool {
	fields := strings.Fields(use)
	if len(fields) < 2 {
		return false
	}
	for _, f := range fields[1:] {
		switch strings.Trim(f, "[]<>.") {
		case "subcommand", "command", "flags", "global-flags":
			continue
		}
		return true
	}
	return false
}
