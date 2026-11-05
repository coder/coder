import type { Meta, StoryObj } from "@storybook/react-vite";
import {
	MockFoundationOutputChange,
	MockFoundationPlanSummary,
} from "#/testHelpers/entities";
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
			{ ...MockFoundationOutputChange, actions: ["delete"] },
			{
				...MockFoundationOutputChange,
				name: "cache_endpoint",
				actions: ["create"],
				after_unknown: true,
			},
			{
				...MockFoundationOutputChange,
				name: "allowed_cidrs",
				actions: ["no-op"],
			},
		],
	},
};

export const BreakingOutputChanges: Story = {
	args: {
		outputChanges: [
			{
				...MockFoundationOutputChange,
				name: "allowed_cidrs",
				type_changed: true,
			},
			{
				...MockFoundationOutputChange,
				name: "cache_password",
				sensitive: true,
				sensitivity_changed: true,
			},
			{
				...MockFoundationOutputChange,
				name: "cache_port",
				sensitive: true,
				type_changed: true,
				sensitivity_changed: true,
			},
			{ ...MockFoundationOutputChange, actions: ["delete"] },
		],
	},
};

export const NoChanges: Story = {
	args: { resourceChanges: [], outputChanges: [] },
};
