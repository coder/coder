// The Coder MCP server's workspace tools share arguments, behavior, and
// results with the built-in chat tools (see codersdk/toolsdk/workspace.go).
// They only add a workspace argument, so they render with the built-in UI.
const coderMCPWorkspaceToolNames: ReadonlyMap<string, string> = new Map([
	["coder_workspace_execute", "execute"],
	["coder_workspace_process_output", "process_output"],
	["coder_workspace_process_signal", "process_signal"],
	["coder_workspace_read_file", "read_file"],
	["coder_workspace_write_file", "write_file"],
	["coder_workspace_edit_files", "edit_files"],
]);

// chatd prefixes MCP tool names with the server slug and this separator.
const mcpToolNameSeparator = "__";

/**
 * Returns the built-in tool name that renders an MCP tool call, or the
 * name unchanged when the call is not a Coder MCP workspace tool.
 */
export const getRenderToolName = (
	name: string,
	mcpServerConfigId: string | undefined,
): string => {
	if (!mcpServerConfigId) {
		return name;
	}
	const separatorIndex = name.lastIndexOf(mcpToolNameSeparator);
	if (separatorIndex <= 0) {
		return name;
	}
	const toolName = name.slice(separatorIndex + mcpToolNameSeparator.length);
	return coderMCPWorkspaceToolNames.get(toolName) ?? name;
};
