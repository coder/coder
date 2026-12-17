import type { Foundation } from "#/api/typesGenerated";
import type { FoundationPermissions } from "#/modules/permissions/foundations";
import {
	MockFoundation,
	MockFoundationPermissions,
	MockNeverAppliedFoundation,
} from "#/testHelpers/foundations";
import {
	canStartFoundationDestroyPlan,
	canStartFoundationPlan,
} from "./foundationState";

const mockReadOnlyPermissions: FoundationPermissions = {
	...MockFoundationPermissions,
	canUpdateFoundation: false,
};

const mockStateNotStoredFoundation: Foundation = {
	...MockFoundation,
	state_may_be_incomplete: true,
};

const mockFailedFoundationWithIncompleteState: Foundation = {
	...mockStateNotStoredFoundation,
	status: "failed",
};

describe("canStartFoundationPlan", () => {
	it.each<[string, boolean, Foundation, FoundationPermissions]>([
		["a stored state", true, MockFoundation, MockFoundationPermissions],
		["no update", false, MockFoundation, mockReadOnlyPermissions],
		[
			"a state not stored",
			false,
			mockStateNotStoredFoundation,
			MockFoundationPermissions,
		],
		[
			"a failed build's incomplete state",
			true,
			mockFailedFoundationWithIncompleteState,
			MockFoundationPermissions,
		],
	])("with %s: %s", (_, expected, foundation, permissions) => {
		expect(canStartFoundationPlan(foundation, permissions)).toBe(expected);
	});
});

describe("canStartFoundationDestroyPlan", () => {
	it.each<[string, boolean, Foundation, FoundationPermissions]>([
		["a state", true, MockFoundation, MockFoundationPermissions],
		["no state", false, MockNeverAppliedFoundation, MockFoundationPermissions],
		["no update", false, MockFoundation, mockReadOnlyPermissions],
		[
			"a state not stored",
			false,
			mockStateNotStoredFoundation,
			MockFoundationPermissions,
		],
	])("with %s: %s", (_, expected, foundation, permissions) => {
		expect(canStartFoundationDestroyPlan(foundation, permissions)).toBe(
			expected,
		);
	});
});
