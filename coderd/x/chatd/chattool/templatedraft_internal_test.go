package chattool

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/aitemplate"
)

func TestTemplateFileChanges(t *testing.T) {
	t.Parallel()

	text := func(s string) *string { return &s }
	files := map[string]string{
		"main.tf":   "a = 1\nb = 2\n",
		"README.md": "# Old\n",
	}

	t.Run("ReplacesTextThatOccursOnce", func(t *testing.T) {
		t.Parallel()
		changes, err := templateFileChanges(files, []templateFileEdit{
			{Path: "main.tf", OldText: "b = 2", NewText: "b = 3"},
		})
		require.NoError(t, err)
		require.Equal(t, []aitemplate.FileChange{{Path: "main.tf", Content: text("a = 1\nb = 3\n")}}, changes)
	})

	t.Run("EditsToOneFileBuildOnEachOther", func(t *testing.T) {
		t.Parallel()
		changes, err := templateFileChanges(files, []templateFileEdit{
			{Path: "main.tf", OldText: "a = 1", NewText: "a = 9"},
			{Path: "main.tf", OldText: "a = 9", NewText: "a = 10"},
		})
		require.NoError(t, err)
		require.Equal(t, []aitemplate.FileChange{{Path: "main.tf", Content: text("a = 10\nb = 2\n")}}, changes)
	})

	t.Run("EmptyOldTextCreatesOrReplacesTheFile", func(t *testing.T) {
		t.Parallel()
		changes, err := templateFileChanges(files, []templateFileEdit{
			{Path: "new.tf", NewText: "c = 1\n"},
			{Path: "README.md", NewText: "# New\n"},
		})
		require.NoError(t, err)
		require.Equal(t, []aitemplate.FileChange{
			{Path: "new.tf", Content: text("c = 1\n")},
			{Path: "README.md", Content: text("# New\n")},
		}, changes)
	})

	t.Run("DeleteRemovesTheFile", func(t *testing.T) {
		t.Parallel()
		changes, err := templateFileChanges(files, []templateFileEdit{{Path: "README.md", Delete: true}})
		require.NoError(t, err)
		require.Equal(t, []aitemplate.FileChange{{Path: "README.md", Content: nil}}, changes)
	})

	t.Run("RefusesTextThatIsMissingOrRepeated", func(t *testing.T) {
		t.Parallel()
		_, err := templateFileChanges(files, []templateFileEdit{{Path: "main.tf", OldText: "c = 3", NewText: "x"}})
		require.ErrorContains(t, err, "old_text must occur exactly once, found 0 times")

		_, err = templateFileChanges(files, []templateFileEdit{{Path: "main.tf", OldText: " = ", NewText: "x"}})
		require.ErrorContains(t, err, "old_text must occur exactly once, found 2 times")

		_, err = templateFileChanges(files, []templateFileEdit{{Path: "missing.tf", OldText: "a", NewText: "b"}})
		require.ErrorContains(t, err, "the file does not exist")

		_, err = templateFileChanges(files, []templateFileEdit{{Path: " ", NewText: "b"}})
		require.ErrorContains(t, err, "every edit needs a path")
	})
}
