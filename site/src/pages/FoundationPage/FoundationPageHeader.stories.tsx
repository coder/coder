import type { Meta, StoryObj } from "@storybook/react-vite";
import {
	MockDefaultOrganization,
	MockFoundation,
	MockFoundationNeedsReconciliation,
	MockFoundationNeverApplied,
	MockFoundationPermissions,
} from "#/testHelpers/entities";
import { FoundationBuildButtons } from "./FoundationBuildButtons";
import { FoundationPageHeader } from "./FoundationPageHeader";

const meta: Meta<typeof FoundationPageHeader> = {
	title: "pages/FoundationPage/FoundationPageHeader",
	component: FoundationPageHeader,
	args: { foundation: MockFoundation },
};

export default meta;
type Story = StoryObj<typeof FoundationPageHeader>;

export const Applied: Story = {};

export const NeverAppliedWithoutDescription: Story = {
	args: { foundation: MockFoundationNeverApplied },
};

export const NeedsReconciliation: Story = {
	args: { foundation: MockFoundationNeedsReconciliation },
};

export const WithoutDisplayNameOrIcon: Story = {
	args: {
		foundation: { ...MockFoundation, display_name: "", icon: "" },
	},
};

export const WithBuildActions: Story = {
	args: {
		actions: (
			<FoundationBuildButtons
				foundation={MockFoundation}
				organizationName={MockDefaultOrganization.name}
				permissions={MockFoundationPermissions}
			/>
		),
	},
};
