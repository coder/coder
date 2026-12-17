import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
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

export const FeatureDisabled: Story = {};

export const LoadingState: Story = {
	args: {
		adminSettings: undefined,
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
};

export const Saving: Story = {
	args: {
		isSavingAdminSetting: true,
	},
};

export const SaveError: Story = {
	args: {
		isSaveAdminSettingError: true,
	},
};
