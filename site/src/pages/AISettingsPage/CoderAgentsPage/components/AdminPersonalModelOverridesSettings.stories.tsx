import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, within } from "storybook/test";
import { AdminPersonalModelOverridesSettings } from "./AdminPersonalModelOverridesSettings";

const baseArgs = {
	adminSettings: { allow_users: false },
	adminSettingsError: undefined,
	onRetryAdminSettings: fn(),
	isRetryingAdminSettings: false,
	onSaveAdminSetting: fn(),
	isSavingAdminSetting: false,
	isSaveAdminSettingError: false,
};

const meta = {
	title:
		"pages/AISettingsPage/CoderAgentsPage/components/AdminPersonalModelOverridesSettings",
	component: AdminPersonalModelOverridesSettings,
	args: baseArgs,
} satisfies Meta<typeof AdminPersonalModelOverridesSettings>;

export default meta;
type Story = StoryObj<typeof AdminPersonalModelOverridesSettings>;

export const FeatureDisabled: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const toggle = await canvas.findByRole("switch", {
			name: "Allow personal model overrides",
		});

		await canvas.findByText("Allow personal model overrides");
		expect(toggle).not.toBeChecked();
	},
};

export const LoadingState: Story = {
	args: {
		adminSettings: undefined,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await canvas.findByText("Loading personal model override settings...");
		expect(
			canvas.getByRole("switch", {
				name: "Allow personal model overrides",
			}),
		).toBeDisabled();
	},
};

export const LoadError: Story = {
	args: {
		adminSettings: undefined,
		adminSettingsError: new Error("Failed to load personal model overrides."),
	},
};

export const FeatureEnabled: Story = {
	args: {
		adminSettings: { allow_users: true },
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const toggle = await canvas.findByRole("switch", {
			name: "Allow personal model overrides",
		});

		expect(toggle).toBeChecked();
	},
};

export const Saving: Story = {
	args: {
		isSavingAdminSetting: true,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const toggle = await canvas.findByRole("switch", {
			name: "Allow personal model overrides",
		});

		expect(toggle).toBeDisabled();
	},
};

export const SaveError: Story = {
	args: {
		isSaveAdminSettingError: true,
	},
};
