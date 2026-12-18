package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/serpent"
)

func testTree() *node {
	var s string
	verbose := serpent.Option{Flag: "verbose", Value: serpent.StringOf(&s)}
	root := &serpent.Command{
		Use: "coder",
		Options: serpent.OptionSet{
			{Flag: "url", Value: serpent.StringOf(&s)},
			verbose,
			{Flag: "verbose-old", Value: serpent.StringOf(&s), Hidden: true, UseInstead: []serpent.Option{verbose}},
		},
	}
	sharing := &serpent.Command{Use: "sharing [subcommand]", Aliases: []string{"share"}}
	sharing.AddSubcommands(&serpent.Command{
		Use:     "add <workspace>",
		Aliases: []string{"share"},
		Options: serpent.OptionSet{{Flag: "user", Value: serpent.StringOf(&s)}},
	})
	root.AddSubcommands(
		sharing,
		&serpent.Command{Use: "ssh <workspace>"},
		&serpent.Command{Use: "ls", Aliases: []string{"list"}},
		&serpent.Command{Use: "old", Deprecated: "use 'coder ssh' instead"},
		&serpent.Command{Use: "legacy", Hidden: true},
	)
	return newTree(root, overrides{
		preferred:  map[string]string{"coder ls": "list"},
		deprecated: map[string]string{"coder legacy": "use 'coder ssh' instead"},
	})
}

func TestCheckMarkdown(t *testing.T) {
	t.Parallel()
	tree := testTree()
	for _, tc := range []struct {
		name string
		md   string
		want []string
	}{
		{"valid inline", "Run `coder sharing add ws --user alice`.", nil},
		{"global flag", "Run `coder ssh ws --url https://x`.", nil},
		{"unknown command", "Run `coder shares`.", []string{`"coder" has no subcommand "shares"`}},
		{"unknown subcommand", "Run `coder sharing shares ws`.", []string{`"coder sharing" has no subcommand "shares"`}},
		{"alias", "Run `coder share add ws`.", []string{`use "coder sharing", not "coder share"`}},
		{"subcommand alias", "Run `coder sharing share ws`.", []string{`use "coder sharing add", not "coder sharing share"`}},
		{"preferred alias", "Run `coder list`.", nil},
		{"canonical name with a preferred alias", "Run `coder ls`.", []string{`use "coder list", not "coder ls"`}},
		{"deprecated command", "Run `coder old`.", []string{`"coder old" is deprecated: use 'coder ssh' instead`}},
		{"deprecated by override", "Run `coder legacy`.", []string{`"coder legacy" is deprecated: use 'coder ssh' instead`}},
		{"deprecated flag", "Run `coder ssh ws --verbose-old`.", []string{`"coder ssh" flag --verbose-old is deprecated: use --verbose instead`}},
		{"positional args", "Run `coder ssh my-workspace`.", nil},
		{"unknown flag", "```sh\ncoder sharing add ws --users alice\n```", []string{`"coder sharing add" has no flag --users`}},
		{"continuation", "```sh\ncoder sharing add ws \\\n  --group sre\n```", []string{`"coder sharing add" has no flag --group`}},
		{"after separator", "```sh\ncoder ssh ws -- ls --all\n```", nil},
		{"prompt in a shell block", "```sh\n$ coder ls\n```", []string{`use "coder list", not "coder ls"`}},
		{"console output", "```console\n$ coder ssh ws\ncoder is running\n```", nil},
		{"other language", "```yaml\ncoder something: true\n```", nil},
		{"ignore marker", "Run `coder shares`. " + ignoreMarker, nil},
		{"off block", offMarker + "\n\n| `coder shares` |\n\n" + onMarker + "\nRun `coder shares`.", []string{`"coder" has no subcommand "shares"`}},
		{"entrypoint", "`coder gitaskpass` prints a warning.", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var got []string
			for _, p := range checkMarkdown(tree, tc.md) {
				got = append(got, p.msg)
			}
			require.Equal(t, tc.want, got)
		})
	}
}
