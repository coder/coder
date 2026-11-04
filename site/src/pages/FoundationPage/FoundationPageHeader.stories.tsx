import type { Meta, StoryObj } from "@storybook/react-vite";
import {
	MockFoundation,
	MockFoundationNeedsReconciliation,
	MockFoundationNeverApplied,
} from "#/testHelpers/entities";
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
