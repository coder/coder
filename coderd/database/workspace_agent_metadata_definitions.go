package database

import (
	"encoding/json"
	"fmt"
)

// WorkspaceAgentMetadataDefinition describes a metadata item configured on a
// coder_agent block. Definitions are immutable for the lifetime of an agent.
//
// A durable copy lives in workspace_agents.metadata_definitions because the
// workspace_agent_metadata table is UNLOGGED and loses all of its rows during
// a Postgres crash recovery or failover. The values collected by the agent are
// refreshed on every report, so only the definitions need to survive.
type WorkspaceAgentMetadataDefinition struct {
	Key          string `json:"key"`
	DisplayName  string `json:"display_name"`
	Script       string `json:"script"`
	Timeout      int64  `json:"timeout"`
	Interval     int64  `json:"interval"`
	DisplayOrder int32  `json:"display_order"`
}

// EncodeWorkspaceAgentMetadataDefinitions serializes definitions for storage
// in workspace_agents.metadata_definitions.
func EncodeWorkspaceAgentMetadataDefinitions(definitions []WorkspaceAgentMetadataDefinition) ([]byte, error) {
	return json.Marshal(definitions)
}

// DecodeWorkspaceAgentMetadataDefinitions reads definitions from
// workspace_agents.metadata_definitions. A missing value is not an error: agents
// created before the column was introduced simply have no durable copy.
func DecodeWorkspaceAgentMetadataDefinitions(raw json.RawMessage) ([]WorkspaceAgentMetadataDefinition, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var definitions []WorkspaceAgentMetadataDefinition
	if err := json.Unmarshal(raw, &definitions); err != nil {
		return nil, fmt.Errorf("decode workspace agent metadata definitions: %w", err)
	}
	return definitions, nil
}
