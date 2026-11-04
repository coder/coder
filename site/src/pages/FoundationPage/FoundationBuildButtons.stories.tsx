import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";
import {
	MockDefaultOrganization,
	MockFoundation,
	MockFoundationApplying,
	MockFoundationNeedsReconciliation,
	MockFoundationNeverApplied,
	MockFoundationPermissions,
} from "#/testHelpers/entities";
import { FoundationBuildButtons } from "./FoundationBuildButtons";

const meta: Meta<typeof FoundationBuildButtons> = {
	title: "pages/FoundationPage/FoundationBuildButtons",
	component: FoundationBuildButtons,
	decorators: [
		(Story) => (
			<div className="flex items-center gap-2 p-16">
				<Story />
			</div>
		),
	],
	args: {
		foundation: MockFoundation,
		organizationName: MockDefaultOrganization.name,
		permissions: MockFoundationPermissions,
	},
};

export default meta;
type Story = StoryObj<typeof FoundationBuildButtons>;

export const Available: Story = {};

export const PlanOnly: Story = {
	args: {
		permissions: { ...MockFoundationPermissions, applyFoundation: false },
	},
};

export const WithoutVersions: Story = {
	args: {
		foundation: { ...MockFoundationNeverApplied, latest_version_id: undefined },
	},
	// Hovers Plan so the screenshot shows why it is unavailable.
	play: async ({ canvasElement }) => {
		await userEvent.hover(
			within(canvasElement).getByRole("button", { name: "Plan" }),
		);
	},
};

export const WhileApplying: Story = {
	args: {
		foundation: MockFoundationApplying,
	},
	// Hovers Destroy so the screenshot shows why it is unavailable.
	play: async ({ canvasElement }) => {
		await userEvent.hover(
			within(canvasElement).getByRole("button", { name: "Destroy…" }),
		);
	},
};

export const NeedsReconciliation: Story = {
	args: { foundation: MockFoundationNeedsReconciliation },
	// Hovers Apply so the screenshot shows why it is unavailable.
	play: async ({ canvasElement }) => {
		await userEvent.hover(
			within(canvasElement).getByRole("button", { name: "Apply…" }),
		);
	},
};

export const NothingToDestroy: Story = {
	args: { foundation: MockFoundationNeverApplied },
	// Hovers Destroy so the screenshot shows why it is unavailable.
	play: WhileApplying.play,
};
