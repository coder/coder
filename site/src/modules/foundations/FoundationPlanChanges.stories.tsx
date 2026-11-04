import type { Meta, StoryObj } from "@storybook/react-vite";
import { MockFoundationPlanSummary } from "#/testHelpers/entities";
import { FoundationPlanChanges } from "./FoundationPlanChanges";

const meta: Meta<typeof FoundationPlanChanges> = {
	title: "modules/foundations/FoundationPlanChanges",
	component: FoundationPlanChanges,
	args: {
		resourceChanges: MockFoundationPlanSummary.resource_changes,
		outputChanges: MockFoundationPlanSummary.output_changes,
	},
};

export default meta;
type Story = StoryObj<typeof FoundationPlanChanges>;

export const Changes: Story = {};

export const DestructiveChanges: Story = {
	args: {
		resourceChanges: [
			{ address: "kubernetes_namespace.workspaces", actions: ["delete"] },
			{
				address: "kubernetes_secret.cache_credentials",
				actions: ["create", "delete"],
			},
			{ address: "terraform_data.imported", actions: ["no-op"] },
			{ address: "kubernetes_namespace.cache", actions: ["create"] },
		],
		outputChanges: [
			{
				name: "namespace",
				actions: ["delete"],
				after_unknown: false,
				sensitive: false,
			},
			{
				name: "cache_endpoint",
				actions: ["create"],
				after_unknown: true,
				sensitive: false,
			},
			{
				name: "allowed_cidrs",
				actions: ["no-op"],
				after_unknown: false,
				sensitive: false,
			},
		],
	},
};

export const NoChanges: Story = {
	args: { resourceChanges: [], outputChanges: [] },
};
