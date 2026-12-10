package computeruse_test

import (
	"testing"

	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/chatd/chatopenai/computeruse"
)

func TestComputerUseResultProviderMetadata(t *testing.T) {
	t.Parallel()

	md := computeruse.ResultProviderMetadata(fantasy.NewImageResponse([]byte("png"), "image/png"))
	opts, ok := md[fantasyopenai.Name].(*fantasyopenai.ComputerCallOutputOptions)
	require.True(t, ok)
	require.Equal(t, "original", opts.Detail)

	for _, resp := range []fantasy.ToolResponse{
		fantasy.NewTextErrorResponse("failed"),
		fantasy.NewTextResponse("ok"),
		fantasy.NewImageResponse(nil, "image/png"),
		fantasy.NewImageResponse([]byte("png"), "application/octet-stream"),
	} {
		require.Nil(t, computeruse.ResultProviderMetadata(resp))
	}
}

func TestDesktopActions(t *testing.T) {
	t.Parallel()

	parse := func(t *testing.T, raw string) []computeruse.DesktopAction {
		t.Helper()
		in, err := computeruse.ParseInput(raw)
		require.NoError(t, err)
		actions, err := computeruse.DesktopActions(in, 1440, 900)
		require.NoError(t, err)
		return actions
	}

	// Modifier wrapping + release cleanup.
	mod := parse(t, `{"call_id":"c1","actions":[{"type":"click","button":"left","x":70,"y":80,"keys":["ctrl","shift"]}]}`)
	require.Len(t, mod, 5)
	require.Equal(t, []string{"key_down", "key_down", "left_click", "key_up", "key_up"},
		[]string{mod[0].Action.Action, mod[1].Action.Action, mod[2].Action.Action, mod[3].Action.Action, mod[4].Action.Action})
	require.Equal(t, []string{"ctrl", "shift", "shift", "ctrl"},
		[]string{*mod[0].Action.Text, *mod[1].Action.Text, *mod[3].Action.Text, *mod[4].Action.Text})
	require.Equal(t, [][]string{{"ctrl"}, {"ctrl", "shift"}, {"ctrl", "shift"}, {"ctrl", "shift"}, {"ctrl"}},
		[][]string{mod[0].ReleaseKeysOnFailure, mod[1].ReleaseKeysOnFailure, mod[2].ReleaseKeysOnFailure, mod[3].ReleaseKeysOnFailure, mod[4].ReleaseKeysOnFailure})

	// Drag release cleanup.
	drag := parse(t, `{"call_id":"c2","actions":[{"type":"drag","path":[{"x":1,"y":2},{"x":3,"y":4}]}]}`)
	require.Len(t, drag, 4)
	require.Equal(t, "left_mouse_down", drag[1].Action.Action)
	require.True(t, drag[1].ReleaseMouseOnFailure)
	require.Equal(t, "left_mouse_up", drag[3].Action.Action)
	require.True(t, drag[3].ReleaseMouseOnFailure)

	// Default empty click button -> left_click.
	empty := parse(t, `{"call_id":"c3","actions":[{"type":"click","x":70,"y":80}]}`)
	require.Len(t, empty, 1)
	require.Equal(t, "left_click", empty[0].Action.Action)

	// Back/forward click buttons map to alt+Left/alt+Right.
	for _, tc := range []struct{ btn, key string }{{"back", "alt+Left"}, {"forward", "alt+Right"}} {
		a := parse(t, `{"call_id":"c4","actions":[{"type":"click","button":"`+tc.btn+`","x":70,"y":80}]}`)
		require.Len(t, a, 2)
		require.Equal(t, "mouse_move", a[0].Action.Action)
		require.Equal(t, "key", a[1].Action.Action)
		require.Equal(t, tc.key, *a[1].Action.Text)
	}

	// Unsupported double-click button.
	in, err := computeruse.ParseInput(`{"call_id":"c5","actions":[{"type":"double_click","button":"right","x":70,"y":80}]}`)
	require.NoError(t, err)
	_, err = computeruse.DesktopActions(in, 1440, 900)
	require.ErrorContains(t, err, `unsupported OpenAI double-click button "right"`)

	// Scroll pixel conversion.
	scroll := parse(t, `{"call_id":"c6","actions":[{"type":"scroll","x":70,"y":80,"scroll_y":401,"scroll_x":-99}]}`)
	require.Len(t, scroll, 3)
	require.Equal(t, "down", *scroll[1].Action.ScrollDirection)
	require.Equal(t, 5, *scroll[1].Action.ScrollAmount)
	require.Equal(t, "left", *scroll[2].Action.ScrollDirection)
	require.Equal(t, 1, *scroll[2].Action.ScrollAmount)
}
