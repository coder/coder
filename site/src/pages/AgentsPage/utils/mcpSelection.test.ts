import { beforeEach, describe, expect, it } from "vitest";
import type { MCPServerConfig } from "#/api/typesGenerated";
import { MockMCPServerConfig } from "#/testHelpers/chatEntities";
import {
	getDefaultMCPSelection,
	getSavedMCPSelection,
	mcpSelectionStorageKey,
	saveMCPSelection,
} from "./mcpSelection";

const buildServer = (
	overrides: Partial<MCPServerConfig> & { id: string },
): MCPServerConfig => ({
	...MockMCPServerConfig,
	display_name: overrides.id,
	transport: "sse",
	url: "",
	...overrides,
});

const organizationId = "organization-1";
const legacyKey = "agents.selected-mcp-server-ids";

const stored = (orgId = organizationId): unknown => {
	const raw = localStorage.getItem(mcpSelectionStorageKey(orgId));
	return raw === null ? null : JSON.parse(raw);
};

const overrides = (optIn: string[], optOut: string[]) => ({
	version: 2,
	optIn,
	optOut,
});

describe("MCP selection persistence", () => {
	const servers = [
		buildServer({ id: "s1", availability: "force_on" }),
		buildServer({ id: "s2", availability: "default_on" }),
		buildServer({ id: "s3", availability: "default_off" }),
	];

	beforeEach(() => {
		localStorage.clear();
	});

	describe("saveMCPSelection", () => {
		it("stores only choices that differ from the defaults", () => {
			saveMCPSelection(organizationId, ["s1", "s2", "s3"], servers);
			expect(stored()).toEqual(overrides(["s3"], []));
		});

		it("stores an opt-out for a deselected default-on server", () => {
			saveMCPSelection(organizationId, ["s1"], servers);
			expect(stored()).toEqual(overrides([], ["s2"]));
		});

		it("never stores force_on servers", () => {
			saveMCPSelection(organizationId, [], servers);
			expect(stored()).toEqual(overrides([], ["s2"]));
		});

		it("stores an unshared force_on server as an explicit opt-in", () => {
			const unshared = buildServer({
				id: "s4",
				availability: "force_on",
				acl_granted: false,
			});
			saveMCPSelection(
				organizationId,
				["s1", "s2", "s4"],
				[...servers, unshared],
			);
			expect(stored()).toEqual(overrides(["s4"], []));
		});

		it("keeps overrides for servers that are not currently listed", () => {
			saveMCPSelection(organizationId, ["s1", "s2", "s3"], servers);
			saveMCPSelection(organizationId, ["s1"], [servers[0], servers[1]]);
			expect(stored()).toEqual(overrides(["s3"], ["s2"]));
		});

		it("keeps selections separate by organization", () => {
			const otherOrganizationId = "organization-2";
			saveMCPSelection(organizationId, ["s1", "s2", "s3"], servers);
			saveMCPSelection(otherOrganizationId, ["s1"], servers);

			expect(stored()).toEqual(overrides(["s3"], []));
			expect(stored(otherOrganizationId)).toEqual(overrides([], ["s2"]));
		});
	});

	describe("getSavedMCPSelection", () => {
		it("returns null when nothing is stored", () => {
			expect(getSavedMCPSelection(organizationId, servers)).toBeNull();
		});

		it("returns null when the server list is empty", () => {
			saveMCPSelection(organizationId, ["s1", "s2"], servers);
			expect(getSavedMCPSelection(organizationId, [])).toBeNull();
		});

		it("returns null for invalid JSON", () => {
			localStorage.setItem(mcpSelectionStorageKey(organizationId), "not-json");
			expect(getSavedMCPSelection(organizationId, servers)).toBeNull();
		});

		it("returns null when the stored value is neither overrides nor an array", () => {
			localStorage.setItem(
				mcpSelectionStorageKey(organizationId),
				'"a string"',
			);
			expect(getSavedMCPSelection(organizationId, servers)).toBeNull();
		});

		it("round-trips a selection", () => {
			saveMCPSelection(organizationId, ["s1", "s3"], servers);
			expect(getSavedMCPSelection(organizationId, servers)).toEqual([
				"s1",
				"s3",
			]);
		});

		it("filters out servers that no longer exist or are disabled", () => {
			saveMCPSelection(
				organizationId,
				["s1", "s2", "s3", "s4"],
				[...servers, buildServer({ id: "s4", availability: "default_off" })],
			);
			expect(
				getSavedMCPSelection(organizationId, [
					...servers,
					buildServer({ id: "s4", enabled: false }),
				]),
			).toEqual(["s1", "s2", "s3"]);
		});

		it("always includes force_on servers", () => {
			saveMCPSelection(organizationId, [], servers);
			expect(getSavedMCPSelection(organizationId, servers)).toEqual(["s1"]);
		});

		it("picks up a server that became default_on after the selection was saved", () => {
			saveMCPSelection(organizationId, ["s1", "s2"], servers);
			const result = getSavedMCPSelection(organizationId, [
				...servers,
				buildServer({ id: "s5", availability: "default_on" }),
			]);
			expect(result).toEqual(["s1", "s2", "s5"]);
		});

		it("drops a default server once its ACL stops sharing it with the caller", () => {
			// An admin toggles s3 on while s1 (force_on) and s2 (default_on)
			// are shared with them, which saves the selection.
			saveMCPSelection(organizationId, ["s1", "s2", "s3"], servers);

			// Both are later unshared from the admin, who can still list them.
			const unshared = [
				buildServer({ id: "s1", availability: "force_on", acl_granted: false }),
				buildServer({
					id: "s2",
					availability: "default_on",
					acl_granted: false,
				}),
				servers[2],
			];
			expect(getSavedMCPSelection(organizationId, unshared)).toEqual(["s3"]);
		});

		it("keeps a deliberate opt-in to an unshared server", () => {
			const unshared = [
				...servers,
				buildServer({
					id: "s4",
					availability: "default_on",
					acl_granted: false,
				}),
			];
			saveMCPSelection(organizationId, ["s1", "s2", "s4"], unshared);
			expect(getSavedMCPSelection(organizationId, unshared)).toEqual([
				"s1",
				"s2",
				"s4",
			]);
		});

		describe("legacy array selections", () => {
			it("migrates to overrides, dropping default servers the caller is no longer shared", () => {
				localStorage.setItem(
					mcpSelectionStorageKey(organizationId),
					JSON.stringify(["s1", "s2", "s3", "s4"]),
				);
				const withUnshared = [
					...servers,
					buildServer({
						id: "s4",
						availability: "force_on",
						acl_granted: false,
					}),
				];

				expect(getSavedMCPSelection(organizationId, withUnshared)).toEqual([
					"s1",
					"s2",
					"s3",
				]);
				expect(stored()).toEqual(overrides(["s3"], []));
			});

			it("treats a missing default_on server as an opt-out", () => {
				localStorage.setItem(
					mcpSelectionStorageKey(organizationId),
					JSON.stringify([]),
				);
				expect(getSavedMCPSelection(organizationId, servers)).toEqual(["s1"]);
				expect(stored()).toEqual(overrides([], ["s2"]));
			});

			it("heals a legacy unscoped selection into the organization-scoped key", () => {
				localStorage.setItem(legacyKey, JSON.stringify(["s3"]));

				expect(getSavedMCPSelection(organizationId, servers, true)).toEqual([
					"s1",
					"s3",
				]);
				expect(stored()).toEqual(overrides(["s3"], ["s2"]));
				expect(localStorage.getItem(legacyKey)).toBeNull();
				// Subsequent reads come from the scoped key.
				expect(getSavedMCPSelection(organizationId, servers)).toEqual([
					"s1",
					"s3",
				]);
			});

			it("leaves the legacy selection alone while the server list is empty", () => {
				localStorage.setItem(legacyKey, JSON.stringify(["s3"]));

				expect(getSavedMCPSelection(organizationId, [], true)).toBeNull();
				expect(stored()).toBeNull();
				expect(localStorage.getItem(legacyKey)).toBe(JSON.stringify(["s3"]));
			});

			it("does not read the legacy key for non-default organizations", () => {
				localStorage.setItem(legacyKey, JSON.stringify(["s3"]));

				expect(getSavedMCPSelection(organizationId, servers)).toBeNull();
				expect(stored()).toBeNull();
				expect(localStorage.getItem(legacyKey)).toBe(JSON.stringify(["s3"]));
			});

			it("prefers the scoped key over a lingering legacy selection", () => {
				saveMCPSelection(organizationId, ["s1"], servers);
				localStorage.setItem(legacyKey, JSON.stringify(["s3"]));

				expect(getSavedMCPSelection(organizationId, servers, true)).toEqual([
					"s1",
				]);
				expect(localStorage.getItem(legacyKey)).toBe(JSON.stringify(["s3"]));
			});
		});
	});

	describe("getDefaultMCPSelection", () => {
		it("includes force_on and default_on, excludes default_off", () => {
			expect(getDefaultMCPSelection(servers)).toEqual(["s1", "s2"]);
		});

		it("excludes servers whose ACL excludes the caller", () => {
			const unshared = [
				buildServer({ id: "a", availability: "force_on", acl_granted: false }),
				buildServer({
					id: "b",
					availability: "default_on",
					acl_granted: false,
				}),
			];
			expect(getDefaultMCPSelection(unshared)).toEqual([]);
		});

		it("excludes disabled servers", () => {
			const disabled = [
				buildServer({ id: "a", availability: "default_on", enabled: false }),
			];
			expect(getDefaultMCPSelection(disabled)).toEqual([]);
		});
	});
});
