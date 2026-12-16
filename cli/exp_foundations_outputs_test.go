package cli_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExpFoundationsOutputs(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLIWith(t, foundationsCLIOptions{foundationBuilds: true})
	foundation := f.echoFoundation(t, foundationEchoResponses(t, uuid.NewString()))
	f.applied(t, foundation)

	stdout, _, err := f.run(t, "outputs", foundation.Name)
	require.NoError(t, err)
	assert.Equal(t, []string{"region", `"string"`, `"eu-north-1"`}, tableRow(t, stdout, "region"))
	assert.Equal(t, []string{"token", `"string"`, "(sensitive)"}, tableRow(t, stdout, "token"))
}
