import type { ChatAutomation } from "#/api/typesGenerated";

/** Returns the editor URL for an organization-scoped automation. */
export const editAutomationPath = ({ organization_id, id }: ChatAutomation) =>
	`/agents/automations/${encodeURIComponent(organization_id)}/${encodeURIComponent(id)}/edit`;
