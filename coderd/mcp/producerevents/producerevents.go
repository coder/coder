// Package producerevents records the MCP Events that the Coder MCP server
// produces. Callers record events only when the mcp-server-producer-events
// experiment is enabled, in the transaction of the change that the event
// describes, so an event is written if and only if the change commits.
package producerevents

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/mcp"
)

func insert(ctx context.Context, db database.Store, eventType string, orgID, ownerID, resourceID uuid.UUID, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return xerrors.Errorf("marshal event data: %w", err)
	}
	//nolint:gocritic // The outbox is a system table. Readers authorize each
	// event against the resource it names.
	err = db.InsertMCPServerProducerEvent(dbauthz.AsSystemRestricted(ctx), database.InsertMCPServerProducerEventParams{
		EventType:      eventType,
		OrganizationID: orgID,
		OwnerID:        ownerID,
		ResourceID:     resourceID,
		Data:           raw,
		SkipRepeat:     false,
	})
	if err != nil {
		return xerrors.Errorf("insert %s event: %w", eventType, err)
	}
	return nil
}

// RecordWorkspaceBuildCompleted records the outcome of a workspace build.
// errorCode is the provisioner job error code; the job's error text is left
// out because it can hold template output. Builds of prebuilt workspaces
// are not recorded: no user waits on them.
func RecordWorkspaceBuildCompleted(ctx context.Context, db database.Store, ws database.Workspace, build database.WorkspaceBuild, status mcp.WorkspaceBuildStatus, errorCode string) error {
	if ws.IsPrebuild() {
		return nil
	}
	return insert(ctx, db, mcp.EventWorkspaceBuildCompleted, ws.OrganizationID, ws.OwnerID, ws.ID, mcp.WorkspaceBuildCompletedData{
		WorkspaceID: ws.ID,
		TemplateID:  ws.TemplateID,
		BuildID:     build.ID,
		BuildNumber: build.BuildNumber,
		Transition:  string(build.Transition),
		Status:      status,
		ErrorCode:   errorCode,
	})
}
