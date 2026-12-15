package coderdtest_test

import (
	"net/http"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, testutil.GoleakOptions...)
}

func TestNew(t *testing.T) {
	t.Parallel()
	client := coderdtest.New(t, &coderdtest.Options{
		IncludeProvisionerDaemon: true,
	})
	user := coderdtest.CreateFirstUser(t, client)
	version := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, nil)
	_ = coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
	template := coderdtest.CreateTemplate(t, client, user.OrganizationID, version.ID)
	workspace := coderdtest.CreateWorkspace(t, client, template.ID)
	coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, workspace.LatestBuild.ID)
	coderdtest.AwaitWorkspaceAgents(t, client, workspace.ID)
	_, _ = coderdtest.NewGoogleInstanceIdentity(t, "example", false, "coder")
	_, _ = coderdtest.NewAWSInstanceIdentity(t, "an-instance")
}

func TestAwaitTemplateVersionJobCompletedWithoutLogStreamEnd(t *testing.T) {
	t.Parallel()

	// Without a provisioner daemon, the job stays pending until canceled.
	client := coderdtest.New(t, nil)
	user := coderdtest.CreateFirstUser(t, client)
	version := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, nil)
	versionID := version.ID

	// Canceling a pending job completes it without ending its log stream.
	// Cancel it once the waiter follows the stream, so only polling can
	// observe the completion.
	cancelOnFollow := testutil.RoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		res, err := client.HTTPClient.Transport.RoundTrip(req)
		if err == nil && strings.HasSuffix(req.URL.Path, "/logs") {
			assert.NoError(t, client.CancelTemplateVersion(req.Context(), versionID))
		}
		return res, err
	})
	waitClient := codersdk.New(client.URL,
		codersdk.WithSessionToken(client.SessionToken()),
		codersdk.WithHTTPClient(&http.Client{Transport: cancelOnFollow}),
	)

	version = coderdtest.AwaitTemplateVersionJobCompletedWithTimeout(t, waitClient, versionID, testutil.WaitShort)
	require.Equal(t, codersdk.ProvisionerJobCanceled, version.Job.Status)
}

func TestRandomName(t *testing.T) {
	t.Parallel()

	for range 10 {
		name := coderdtest.RandomName(t)

		require.NotEmpty(t, name, "name should not be empty")
		require.NotContains(t, name, "_", "name should not contain underscores")

		// Should be title cased (e.g., "Happy Einstein").
		words := strings.Split(name, " ")
		require.Len(t, words, 2, "name should have exactly two words")
		for _, word := range words {
			firstRune := []rune(word)[0]
			require.True(t, unicode.IsUpper(firstRune), "word %q should start with uppercase letter", word)
		}
	}
}
