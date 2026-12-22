import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";
import { MockAgentRuntimeHoursFeature } from "#/testHelpers/entities";
import { TotalAgentHoursCard } from "./TotalAgentHoursCard";

const meta: Meta<typeof TotalAgentHoursCard> = {
	title:
		"pages/DeploymentSettingsPage/LicensesSettingsPage/TotalAgentHoursCard",
	component: TotalAgentHoursCard,
	args: {
		feature: {
			...MockAgentRuntimeHoursFeature,
			// 400 hours and 18 minutes: renders as 400.3.
			actual_ms: 400 * 3_600_000 + 18 * 60_000,
		},
	},
};

export default meta;
type Story = StoryObj<typeof TotalAgentHoursCard>;

const openInfoTooltip = async (canvasElement: HTMLElement) => {
	const canvas = within(canvasElement);
	await userEvent.hover(
		canvas.getByRole("button", { name: "Total Agent Hours information" }),
	);
	await within(canvasElement.ownerDocument.body).findByRole("tooltip");
};

export const Default: Story = {
	play: async ({ canvasElement }) => {
		await openInfoTooltip(canvasElement);
	},
};

export const NoSoftLimit: Story = {
	args: {
		feature: {
			...MockAgentRuntimeHoursFeature,
			soft_limit: undefined,
		},
	},
	play: async ({ canvasElement }) => {
		await openInfoTooltip(canvasElement);
	},
};

export const ReachedSoftLimit: Story = {
	args: {
		feature: {
			...MockAgentRuntimeHoursFeature,
			actual: 850,
			actual_ms: 850 * 3_600_000,
		},
	},
	play: async ({ canvasElement }) => {
		await openInfoTooltip(canvasElement);
	},
};

export const ReachedAllocation: Story = {
	args: {
		feature: {
			...MockAgentRuntimeHoursFeature,
			actual: 1000,
			actual_ms: 1000 * 3_600_000,
		},
	},
	play: async ({ canvasElement }) => {
		await openInfoTooltip(canvasElement);
	},
};

export const OverAllocation: Story = {
	args: {
		feature: {
			...MockAgentRuntimeHoursFeature,
			actual: 1200,
			actual_ms: 1200 * 3_600_000,
		},
	},
	play: async ({ canvasElement }) => {
		await openInfoTooltip(canvasElement);
	},
};

export const MissingActual: Story = {
	args: {
		feature: {
			...MockAgentRuntimeHoursFeature,
			actual: undefined,
			actual_ms: undefined,
		},
	},
};

export const MissingUsagePeriod: Story = {
	args: {
		feature: {
			...MockAgentRuntimeHoursFeature,
			usage_period: undefined,
		},
	},
};

export const HardCap: Story = {
	args: {
		feature: {
			...MockAgentRuntimeHoursFeature,
			hard_limit: 1500,
		},
	},
	play: async ({ canvasElement }) => {
		await openInfoTooltip(canvasElement);
	},
};

export const HardCapBetweenSoftLimitAndLimit: Story = {
	args: {
		feature: {
			...MockAgentRuntimeHoursFeature,
			hard_limit: 1500,
			actual: 900,
			actual_ms: 900 * 3_600_000,
		},
	},
	play: async ({ canvasElement }) => {
		await openInfoTooltip(canvasElement);
	},
};

export const HardCapBetweenLimitAndHardCap: Story = {
	args: {
		feature: {
			...MockAgentRuntimeHoursFeature,
			hard_limit: 1500,
			actual: 1200,
			actual_ms: 1200 * 3_600_000,
		},
	},
	play: async ({ canvasElement }) => {
		await openInfoTooltip(canvasElement);
	},
};

export const ReachedHardCap: Story = {
	args: {
		feature: {
			...MockAgentRuntimeHoursFeature,
			hard_limit: 1500,
			actual: 1600,
			actual_ms: 1600 * 3_600_000,
		},
	},
	play: async ({ canvasElement }) => {
		await openInfoTooltip(canvasElement);
	},
};

export const Disabled: Story = {
	args: {
		feature: {
			...MockAgentRuntimeHoursFeature,
			enabled: false,
			entitlement: "not_entitled",
		},
	},
};

export const Unlimited: Story = {
	args: {
		feature: {
			...MockAgentRuntimeHoursFeature,
			limit: undefined,
			soft_limit: undefined,
			actual: 1200,
			// 1,200 hours and 30 minutes: renders as 1,200.5.
			actual_ms: 1200 * 3_600_000 + 30 * 60_000,
		},
	},
	play: async ({ canvasElement }) => {
		await openInfoTooltip(canvasElement);
	},
};

export const ErrorInvalidLimit: Story = {
	args: {
		feature: {
			...MockAgentRuntimeHoursFeature,
			// A negative limit can only come from a decoding bug: the
			// claim-level unlimited sentinel decodes to an omitted limit,
			// never a negative one.
			limit: -100,
		},
	},
};
