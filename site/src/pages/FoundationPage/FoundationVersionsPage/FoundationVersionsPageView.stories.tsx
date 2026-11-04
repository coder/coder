import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";
import type { Foundation, FoundationVersion } from "#/api/typesGenerated";
import {
	MockFoundation,
	MockFoundationNeedsReconciliation,
	MockFoundationNeverApplied,
	MockFoundationOlderVersion,
	MockFoundationVersion,
	mockApiError,
} from "#/testHelpers/entities";
import { FoundationVersionsPageView } from "./FoundationVersionsPageView";

const mockOldestVersion: FoundationVersion = {
	...MockFoundationOlderVersion,
	id: "test-foundation-oldest-version",
	name: "bold-hamilton",
	message: "",
	created_at: "2026-09-01T12:00:00Z",
};

const mockFoundationAppliedOlderVersion: Foundation = {
	...MockFoundation,
	applied_version_id: MockFoundationOlderVersion.id,
};

const meta: Meta<typeof FoundationVersionsPageView> = {
	title: "pages/FoundationPage/FoundationVersionsPageView",
	component: FoundationVersionsPageView,
	args: {
		foundation: mockFoundationAppliedOlderVersion,
		pushCommand: `coder exp foundations push ${MockFoundation.name}`,
		versions: [
			MockFoundationVersion,
			MockFoundationOlderVersion,
			mockOldestVersion,
		],
		error: undefined,
		canPlan: true,
		canRestore: true,
		canApply: true,
		isPlanning: false,
		isRestoring: false,
		onPlan: () => {},
		onRestore: () => {},
		onApply: () => {},
	},
};

export default meta;
type Story = StoryObj<typeof FoundationVersionsPageView>;

export const LatestAndAppliedVersions: Story = {};

export const LatestVersionApplied: Story = {
	args: { foundation: MockFoundation },
};

export const ReadOnly: Story = {
	args: { canPlan: false, canRestore: false, canApply: false },
};

export const VersionActions: Story = {
	// Opens an older version's menu so the screenshot shows every action.
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: `Actions for version ${MockFoundationOlderVersion.name}`,
			}),
		);
	},
};

export const ApplyBlocked: Story = {
	args: {
		foundation: {
			...MockFoundationNeedsReconciliation,
			applied_version_id: MockFoundationOlderVersion.id,
		},
	},
	// Opens the menu so the screenshot shows why Apply is unavailable.
	play: VersionActions.play,
};

export const Loading: Story = {
	args: { versions: undefined },
};

export const Empty: Story = {
	args: {
		foundation: { ...MockFoundationNeverApplied, latest_version_id: undefined },
		versions: [],
	},
};

export const LoadError: Story = {
	args: {
		versions: undefined,
		error: mockApiError({ message: "Internal error fetching versions." }),
	},
};

export const RefetchError: Story = {
	args: {
		error: mockApiError({ message: "Internal error fetching versions." }),
	},
};
