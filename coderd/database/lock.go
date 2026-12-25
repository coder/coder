package database

import (
	"fmt"
	"hash/fnv"

	"github.com/google/uuid"
)

// Well-known lock IDs for lock functions in the database. These should not
// change. If locks are deprecated, they should be kept in this list to avoid
// reusing the same ID.
const (
	LockIDDeploymentSetup = iota + 1
	LockIDEnterpriseDeploymentSetup
	LockIDDBRollup
	LockIDDBPurge
	LockIDNotificationsReportGenerator
	LockIDCryptoKeyRotation
	LockIDReconcilePrebuilds
	LockIDReconcileSystemRoles
	LockIDBoundaryUsageStats
	// Deprecated: Reserved to prevent reuse. Do not use at runtime.
	LockIDAIProvidersEnvSeed
	// Deprecated: Reserved to prevent reuse. Do not use at runtime.
	LockIDChatModelConfigWrites
	LockIDChatCapacityAdmission
	LockIDNotifyUnpricedAIModels
	LockIDWorkspaceShareExpiry
)

// Per-setting advisory lock IDs for the chat instruction settings. These
// derive from the exact site_configs key with GenLockID (FNV-1a 64) instead
// of the sequential LockID* block above, so writers of different settings
// never contend and the IDs cannot collide with any sequentially allocated
// lock ID (different derivation space) or with another subsystem's
// GenLockID output (the key strings are unique to these settings).
var (
	LockIDChatInstructionSystemPrompt = GenLockID("agents_chat_system_prompt")
	LockIDChatInstructionPlanMode     = GenLockID("agents_chat_plan_mode_instructions")
)

// LockIDFirstUserSetup serializes creation of the first user. It is
// derived from a string because the sequential list above has a
// different length on each release branch, and this lock must have the
// same value on all of them.
var LockIDFirstUserSetup = GenLockID("first_user_setup")

// LockIDChatOrganizationSystemPrompt returns the advisory lock ID that
// serializes writes to one organization's chat system prompt.
func LockIDChatOrganizationSystemPrompt(organizationID uuid.UUID) int64 {
	return GenLockID("chat_organization_system_prompt:" + organizationID.String())
}

// LockIDAIModelOrgPrice returns the advisory lock ID that serializes
// changes to one AI Governance model's organization price, so each change
// reads the price it replaces.
func LockIDAIModelOrgPrice(aiModelID uuid.UUID) int64 {
	return GenLockID("ai_model_org_price:" + aiModelID.String())
}

// LockIDChatDebugRunSteps returns the advisory lock ID that serializes
// step numbering within one chat debug run.
func LockIDChatDebugRunSteps(runID uuid.UUID) int64 {
	return GenLockID("chat_debug_run_steps:" + runID.String())
}

// LockIDWorkspaceAgentPortShare returns the advisory lock ID that
// serializes writes to one workspace agent port share, so each write can
// read the row it replaces for the audit log.
func LockIDWorkspaceAgentPortShare(workspaceID uuid.UUID, agentName string, port int32) int64 {
	return GenLockID(fmt.Sprintf("workspace_agent_port_share:%s:%s:%d", workspaceID, agentName, port))
}

// GenLockID generates a unique and consistent lock ID from a given string.
func GenLockID(name string) int64 {
	hash := fnv.New64()
	_, _ = hash.Write([]byte(name))
	// #nosec G115 - Safe conversion as FNV hash should be treated as random value and both uint64/int64 have the same range of unique values
	return int64(hash.Sum64())
}
