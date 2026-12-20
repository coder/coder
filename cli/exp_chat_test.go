package cli_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/pty/ptytest"
	"github.com/coder/coder/v2/testutil"
)

func TestExpChatContextAdd(t *testing.T) {
	t.Parallel()

	t.Run("RequiresPathArgument", func(t *testing.T) {
		t.Parallel()

		// `add` registers a context source identified by <path>, so the path
		// argument is required and a bare invocation is a usage error.
		inv, _ := clitest.New(t, "exp", "chat", "context", "add")

		err := inv.Run()
		require.Error(t, err)
		require.Contains(t, err.Error(), "wanted 1 args but got 0")
	})

	t.Run("RequiresWorkspaceSocket", func(t *testing.T) {
		t.Parallel()

		// Source registration talks to the agent over its local socket, so
		// outside a workspace it fails to connect rather than silently doing
		// nothing. Point at a socket path that does not exist so the dial
		// fails deterministically (and never touches a real agent socket).
		missingSocket := filepath.Join(t.TempDir(), "agent.sock")
		inv, _ := clitest.New(t, "exp", "chat", "context", "add", t.TempDir(),
			"--socket-path", missingSocket)

		err := inv.Run()
		require.Error(t, err)
		require.Contains(t, err.Error(), "inside the workspace")
	})
}

func TestExpChatContextReview(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"Preview", "Cancel", "Apply", "Noninteractive"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			if (mode == "Cancel" || mode == "Apply") && runtime.GOOS == "windows" {
				t.Skip("Windows test PTY uses pipes")
			}
			ctx := testutil.Context(t, testutil.WaitShort)
			fixture, err := os.ReadFile("testdata/context-review/greeting.md")
			require.NoError(t, err)
			path := filepath.Join(t.TempDir(), "SKILL.md")
			require.NoError(t, os.WriteFile(path, bytes.ReplaceAll(fixture, []byte("\n"), []byte("\r\n")), 0o600))
			content, err := os.ReadFile(path)
			require.NoError(t, err)
			content = append(content, []byte("<!-- greeting -->\u200b\x1b\U000e0053\r\n")...)
			chatID := uuid.New()
			requests := make(chan string, 4)
			tokens := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v2/chats/"+chatID.String()+"/context/review" {
					http.NotFound(w, r)
					return
				}
				requests <- r.Method
				if r.Method == http.MethodPut {
					var req codersdk.ApplyChatContextReviewRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						http.Error(w, "invalid request", http.StatusBadRequest)
						return
					}
					tokens <- req.Token
					w.WriteHeader(http.StatusNoContent)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(codersdk.ChatContextReview{
					Token: "v1:preview",
					Changes: []codersdk.ChatContextReviewChange{{
						Before: &codersdk.ChatContextReviewResource{
							Source: "/work/skills/greeting", Kind: codersdk.ChatContextResourceKindSkill,
							Status: codersdk.ChatContextResourceStatusOK, SkillName: "greeting",
							SkillDescription: "Greeting", Content: fixture,
						},
						After: &codersdk.ChatContextReviewResource{
							Source: "/work/skills/greeting", Kind: codersdk.ChatContextResourceKindSkill,
							Status: codersdk.ChatContextResourceStatusOK, SkillName: "greeting",
							SkillDescription: "Friendly greeting", Content: content,
						},
					}},
				})
			}))
			t.Cleanup(server.Close)
			u, err := url.Parse(server.URL)
			require.NoError(t, err)
			client := codersdk.New(u)
			client.SetSessionToken("test-token")
			args := []string{"exp", "chat", "context", "review", chatID.String()}
			if mode != "Preview" {
				args = append(args, "--apply")
			}
			inv, root := clitest.New(t, args...)
			clitest.SetupConfig(t, client, root)

			if mode == "Cancel" || mode == "Apply" {
				terminal := ptytest.New(t)
				inv.Stdin = terminal.Input().Reader
				inv.Stdout = terminal.Output().Writer
				done := make(chan error, 1)
				go func() { done <- inv.WithContext(ctx).Run() }()
				terminal.ExpectMatch(ctx, "Apply reviewed context?")
				if mode == "Cancel" {
					terminal.WriteLine("")
					terminal.ExpectMatch(ctx, "Context refresh canceled.")
				} else {
					terminal.WriteLine("yes")
					terminal.ExpectMatch(ctx, "Refreshed reviewed workspace context")
				}
				require.NoError(t, testutil.TryReceive(ctx, t, done))
			} else {
				var out bytes.Buffer
				inv.Stdin = strings.NewReader("yes\n")
				inv.Stdout = &out
				err := inv.WithContext(ctx).Run()
				if mode == "Noninteractive" {
					require.ErrorContains(t, err, "interactive terminal")
				} else {
					require.NoError(t, err)
					// Keep the control bytes out of failure output.
					require.True(t, strings.Contains(out.String(), "Greeting"))
					require.True(t, strings.Contains(out.String(), "Friendly greeting"))
					require.True(t, strings.Contains(out.String(), `<!-- greeting -->\u200b\x1b\U000e0053\r\n`))
					require.False(t, strings.Contains(out.String(), "\x1b"))
					require.False(t, strings.Contains(out.String(), "\U000e0053"))
				}
			}
			require.Equal(t, http.MethodGet, testutil.TryReceive(ctx, t, requests))
			if mode == "Apply" {
				require.Equal(t, http.MethodPut, testutil.TryReceive(ctx, t, requests))
				require.Equal(t, "v1:preview", testutil.TryReceive(ctx, t, tokens))
			}
			require.Empty(t, requests, "the command submits only an explicitly confirmed review")
		})
	}
}
