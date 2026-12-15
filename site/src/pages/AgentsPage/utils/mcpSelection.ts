import type * as TypesGen from "#/api/typesGenerated";

/**
 * Reports whether Force On applies to the caller. Admins can list servers
 * whose ACL does not share them with the admin, and those stay optional.
 */
export const isForcedOn = (server: TypesGen.MCPServerConfig) =>
	server.availability === "force_on" && server.acl_granted;

/**
 * Reports whether a server is selected by default for the caller: Force On
 * or Default On, and shared with the caller through its ACL.
 */
const isDefaultOn = (server: TypesGen.MCPServerConfig) =>
	server.enabled &&
	server.acl_granted &&
	(server.availability === "force_on" ||
		server.availability === "default_on");

/**
 * Compute the default selection based on server availability policies.
 */
export const getDefaultMCPSelection = (
	servers: readonly TypesGen.MCPServerConfig[],
): string[] => servers.filter(isDefaultOn).map((server) => server.id);

const legacyMCPSelectionStorageKey = "agents.selected-mcp-server-ids";

/** localStorage key for persisting the user's MCP server selection. */
export const mcpSelectionStorageKey = (organizationId: string) =>
	`${legacyMCPSelectionStorageKey}.${organizationId}`;

/**
 * The persisted selection. Only explicit choices are stored: servers the
 * user turned on that are not on by default, and default servers the user
 * turned off. Defaults are resolved from current server metadata on every
 * read, so a server that stops being shared with the user is no longer
 * pre-selected just because it was once on.
 */
type MCPSelectionOverrides = {
	version: 2;
	optIn: string[];
	optOut: string[];
};

const isStringArray = (value: unknown): value is string[] =>
	Array.isArray(value) && value.every((item) => typeof item === "string");

const parseOverrides = (value: unknown): MCPSelectionOverrides | null => {
	if (typeof value !== "object" || value === null || Array.isArray(value)) {
		return null;
	}
	const record = value as Record<string, unknown>;
	if (
		record.version !== 2 ||
		!isStringArray(record.optIn) ||
		!isStringArray(record.optOut)
	) {
		return null;
	}
	return { version: 2, optIn: record.optIn, optOut: record.optOut };
};

/**
 * Convert a legacy stored array, which held the full resolved selection,
 * into overrides. The array cannot tell a deliberate opt-in from a server
 * that was on by default when it was saved, so only Default Off entries
 * are kept as opt-ins, and Force On or Default On entries are dropped and
 * re-derived from the server's current availability and ACL. A Default On
 * server shared with the caller but missing from the array was turned off
 * deliberately, so it becomes an opt-out.
 */
const migrateLegacySelection = (
	ids: readonly string[],
	servers: readonly TypesGen.MCPServerConfig[],
): MCPSelectionOverrides => {
	const saved = new Set(ids);
	const optIn: string[] = [];
	const optOut: string[] = [];
	for (const server of servers) {
		if (!server.enabled) continue;
		if (server.availability === "default_off" && saved.has(server.id)) {
			optIn.push(server.id);
		}
		if (isDefaultOn(server) && !isForcedOn(server) && !saved.has(server.id)) {
			optOut.push(server.id);
		}
	}
	return { version: 2, optIn, optOut };
};

/**
 * Resolve overrides against the current server list. Force On servers
 * shared with the caller are always included.
 */
const resolveSelection = (
	overrides: MCPSelectionOverrides,
	servers: readonly TypesGen.MCPServerConfig[],
): string[] => {
	const optIn = new Set(overrides.optIn);
	const optOut = new Set(overrides.optOut);
	const ids: string[] = [];
	for (const server of servers) {
		if (!server.enabled) continue;
		if (
			isForcedOn(server) ||
			optIn.has(server.id) ||
			(isDefaultOn(server) && !optOut.has(server.id))
		) {
			ids.push(server.id);
		}
	}
	return ids;
};

const writeOverrides = (
	organizationId: string,
	overrides: MCPSelectionOverrides,
): void => {
	localStorage.setItem(
		mcpSelectionStorageKey(organizationId),
		JSON.stringify(overrides),
	);
};

/**
 * Read the persisted MCP selection from localStorage and resolve it
 * against the current server list. Only enabled servers are returned.
 * Returns `null` when nothing is stored (caller should fall back to defaults).
 *
 * A selection stored in the legacy array format is migrated to overrides
 * and rewritten on first read. When `readLegacy` is set (the default
 * organization inherits selections that predate organization scoping), a
 * selection found under the legacy unscoped key is also moved to the
 * organization-scoped key.
 */
export const getSavedMCPSelection = (
	organizationId: string,
	servers: readonly TypesGen.MCPServerConfig[],
	readLegacy = false,
): string[] | null => {
	let raw = localStorage.getItem(mcpSelectionStorageKey(organizationId));
	let fromLegacyKey = false;
	if (raw === null && readLegacy) {
		raw = localStorage.getItem(legacyMCPSelectionStorageKey);
		fromLegacyKey = raw !== null;
	}
	if (raw === null) {
		return null;
	}
	// If the server list is empty (e.g. the query hasn't loaded yet),
	// we can't resolve anything, so signal "unknown" rather than
	// returning an empty array that would be mistaken for "user
	// deliberately deselected everything". Legacy data is left alone
	// until it can be migrated against real server metadata.
	if (servers.length === 0) {
		return null;
	}
	let parsed: unknown;
	try {
		parsed = JSON.parse(raw);
	} catch {
		return null;
	}
	let overrides = parseOverrides(parsed);
	if (overrides === null) {
		if (!Array.isArray(parsed)) {
			return null;
		}
		overrides = migrateLegacySelection(
			parsed.filter((id): id is string => typeof id === "string"),
			servers,
		);
		writeOverrides(organizationId, overrides);
	}
	if (fromLegacyKey) {
		writeOverrides(organizationId, overrides);
		localStorage.removeItem(legacyMCPSelectionStorageKey);
	}
	return resolveSelection(overrides, servers);
};

/**
 * Persist a selection as overrides relative to the current defaults, so
 * servers that are on by default are not pinned on by being saved.
 * Overrides for servers that are not currently listed as enabled are kept,
 * so a server that is briefly disabled or missing keeps the user's choice.
 */
export const saveMCPSelection = (
	organizationId: string,
	ids: readonly string[],
	servers: readonly TypesGen.MCPServerConfig[],
): void => {
	const selected = new Set(ids);
	const known = new Set(
		servers.filter((server) => server.enabled).map((server) => server.id),
	);
	let previous: MCPSelectionOverrides | null = null;
	try {
		const raw = localStorage.getItem(mcpSelectionStorageKey(organizationId));
		previous = raw === null ? null : parseOverrides(JSON.parse(raw));
	} catch {
		previous = null;
	}
	const optIn = (previous?.optIn ?? []).filter((id) => !known.has(id));
	const optOut = (previous?.optOut ?? []).filter((id) => !known.has(id));
	for (const server of servers) {
		if (!server.enabled || isForcedOn(server)) continue;
		const isDefault = isDefaultOn(server);
		if (selected.has(server.id) && !isDefault) {
			optIn.push(server.id);
		} else if (!selected.has(server.id) && isDefault) {
			optOut.push(server.id);
		}
	}
	writeOverrides(organizationId, { version: 2, optIn, optOut });
};
