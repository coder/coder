import type * as TypesGen from "#/api/typesGenerated";
import { isForcedOn } from "../utils/mcpSelection";

/** Reports whether the user must sign in before a chat can use the server. */
export const needsSignIn = (server: TypesGen.MCPServerConfig) =>
	server.auth_type === "oauth2" && !server.auth_connected;

/**
 * Servers the chat's MCP menu lists: those usable right now, plus those
 * the chat selected (or an admin forces on) whose sign-in has lapsed, so
 * the user can see why they stopped working.
 *
 * With `recordedOnly`, only `selectedIds` count as selected. Read-only
 * views of another user's chat set it, because Force On depends on the
 * viewer's ACL grants, not the chat owner's.
 */
export const getMCPMenuServers = (
	servers: readonly TypesGen.MCPServerConfig[],
	selectedIds: readonly string[] | undefined,
	recordedOnly = false,
): {
	server: TypesGen.MCPServerConfig;
	isSelected: boolean;
	isDisconnected: boolean;
}[] =>
	servers.flatMap((server) => {
		const isDisconnected = needsSignIn(server);
		const isSelected =
			(!recordedOnly && isForcedOn(server)) ||
			(selectedIds?.includes(server.id) ?? false);
		return !isDisconnected || isSelected
			? [{ server, isSelected, isDisconnected }]
			: [];
	});

/** Returns selected, connected servers from the enabled server list. */
export const getActiveMCPServers = (
	servers: readonly TypesGen.MCPServerConfig[],
	selectedIds: readonly string[] | undefined,
	recordedOnly = false,
): TypesGen.MCPServerConfig[] =>
	getMCPMenuServers(servers, selectedIds, recordedOnly)
		.filter(({ isSelected, isDisconnected }) => isSelected && !isDisconnected)
		.map(({ server }) => server);

/**
 * Counts OAuth2 servers the user has no connected account for, whatever
 * their availability; callers pass only enabled servers.
 */
export const countMCPServersNeedingSignIn = (
	servers: readonly TypesGen.MCPServerConfig[],
): number => servers.filter(needsSignIn).length;
