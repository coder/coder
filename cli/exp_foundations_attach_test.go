package cli_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestExpFoundationsAttach(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLIWith(t, foundationsCLIOptions{foundationBuilds: true})

	// foundationOf returns the foundation the template is attached to.
	foundationOf := func(t *testing.T, templateID uuid.UUID) *uuid.UUID {
		t.Helper()
		template, err := f.admin.Template(testutil.Context(t, testutil.WaitShort), templateID)
		require.NoError(t, err)
		return template.FoundationID
	}

	t.Run("AttachAndDetach", func(t *testing.T) {
		t.Parallel()
		foundation := f.createFoundation(t, codersdk.CreateFoundationRequest{})
		template := dbgen.Template(t, f.db, database.Template{OrganizationID: f.orgID, CreatedBy: f.ownerID})

		stdout, _, err := f.run(t, "attach", foundation.Name, template.Name)
		require.NoError(t, err)
		assert.Equal(t, "Template \""+template.Name+"\" attached to foundation \""+foundation.Name+"\".\n", stdout)
		assert.Equal(t, &foundation.ID, foundationOf(t, template.ID))

		stdout, _, err = f.run(t, "detach", template.Name)
		require.NoError(t, err)
		assert.Equal(t, "Template \""+template.Name+"\" detached from its foundation.\n", stdout)
		assert.Nil(t, foundationOf(t, template.ID))
	})

	t.Run("DetachNotAttached", func(t *testing.T) {
		t.Parallel()
		template := dbgen.Template(t, f.db, database.Template{OrganizationID: f.orgID, CreatedBy: f.ownerID})

		stdout, _, err := f.run(t, "detach", template.Name)
		require.NoError(t, err)
		assert.Equal(t, "Template \""+template.Name+"\" is not attached to a foundation.\n", stdout)
	})

	t.Run("DetachDropsOutputs", func(t *testing.T) {
		t.Parallel()
		foundation := f.echoFoundation(t, foundationEchoResponses(t, uuid.NewString()))
		f.applied(t, foundation)
		template := dbgen.Template(t, f.db, database.Template{OrganizationID: f.orgID, CreatedBy: f.ownerID})
		_, _, err := f.run(t, "attach", foundation.Name, template.Name)
		require.NoError(t, err)

		_, _, err = f.run(t, "detach", template.Name)
		var sdkErr *codersdk.Error
		require.ErrorAs(t, err, &sdkErr)
		assert.Equal(t, http.StatusConflict, sdkErr.StatusCode())
		assert.Equal(t, &foundation.ID, foundationOf(t, template.ID))

		_, _, err = f.run(t, "detach", template.Name, "--force")
		require.NoError(t, err)
		assert.Nil(t, foundationOf(t, template.ID))
	})
}
