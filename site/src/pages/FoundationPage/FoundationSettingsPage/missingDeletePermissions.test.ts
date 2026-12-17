import type { Foundation } from "#/api/typesGenerated";
import {
	MockFoundation,
	MockNeverAppliedFoundation,
} from "#/testHelpers/foundations";
import { missingDeletePermissions } from "./missingDeletePermissions";

const mockDetachedFoundation: Foundation = {
	...MockNeverAppliedFoundation,
	templates: undefined,
};

describe("missingDeletePermissions", () => {
	it.each<{
		name: string;
		foundation: Foundation;
		canApply: boolean;
		canAttach: boolean;
		expected: string[];
	}>([
		{
			name: "state without apply",
			foundation: { ...mockDetachedFoundation, state_build_id: "build" },
			canApply: false,
			canAttach: true,
			expected: ["apply"],
		},
		{
			name: "a state that may be incomplete without apply",
			foundation: { ...mockDetachedFoundation, state_may_be_incomplete: true },
			canApply: false,
			canAttach: true,
			expected: ["apply"],
		},
		{
			name: "attached templates without attach",
			foundation: { ...MockNeverAppliedFoundation },
			canApply: true,
			canAttach: false,
			expected: ["attach"],
		},
		{
			name: "both",
			foundation: MockFoundation,
			canApply: false,
			canAttach: false,
			expected: ["apply", "attach"],
		},
		{
			name: "nothing with both permissions",
			foundation: MockFoundation,
			canApply: true,
			canAttach: true,
			expected: [],
		},
		{
			name: "nothing without state or attached templates",
			foundation: mockDetachedFoundation,
			canApply: false,
			canAttach: false,
			expected: [],
		},
	])("$name", ({ foundation, canApply, canAttach, expected }) => {
		expect(missingDeletePermissions(foundation, canApply, canAttach)).toEqual(
			expected,
		);
	});
});
