import { describe, expect, it, vi } from "vitest";
import { mockGPT5 } from "../testFixtures";
import { configurationActions } from "./configurationActions";
import type { ConfigurationEditing } from "./configurationRequests";

const mockConfigurationEditing: ConfigurationEditing = {
	canCreate: true,
	canUpdate: true,
	canDelete: true,
	canShare: true,
	organizationDefaultLoaded: true,
	onCreate: vi.fn(),
	onUpdate: vi.fn(),
	onDelete: vi.fn(),
};

const allHandlers = {
	modelUnavailable: false,
	hasDuplicateHandler: true,
	hasManagePermissionsHandler: true,
};

const kinds = (actions: ReturnType<typeof configurationActions>) =>
	actions.map((action) =>
		"blocked" in action && action.blocked
			? `${action.kind} (blocked)`
			: action.kind,
	);

describe("configurationActions", () => {
	it.each([
		{
			name: "offers Set as default on another enabled configuration",
			configuration: { ...mockGPT5, is_default: false, enabled: true },
			editing: mockConfigurationEditing,
			options: allHandlers,
			expected: [
				"toggle",
				"setDefault",
				"duplicate",
				"managePermissions",
				"delete",
			],
		},
		{
			name: "doesn't offer Set as default on a disabled configuration",
			configuration: { ...mockGPT5, is_default: false, enabled: false },
			editing: mockConfigurationEditing,
			options: allHandlers,
			expected: ["toggle", "duplicate", "managePermissions", "delete"],
		},
		{
			name: "keeps only Delete when the model is unavailable",
			configuration: { ...mockGPT5, is_default: false, enabled: true },
			editing: mockConfigurationEditing,
			options: { ...allHandlers, modelUnavailable: true },
			expected: ["delete"],
		},
		{
			name: "follows the user's permissions",
			configuration: { ...mockGPT5, is_default: false, enabled: true },
			editing: {
				...mockConfigurationEditing,
				canUpdate: false,
				canShare: false,
			},
			options: allHandlers,
			expected: ["duplicate", "delete"],
		},
	])("$name", ({ configuration, editing, options, expected }) => {
		expect(
			kinds(configurationActions(configuration, editing, options)),
		).toEqual(expected);
	});
});
