import type { Meta, StoryObj } from "@storybook/react-vite";
import {
	MockGithubExternalAuth,
	mockApiQueryError,
} from "#/testHelpers/entities";
import { AccountExternalAuthPageView } from "./AccountExternalAuthPageView";

const meta: Meta<typeof AccountExternalAuthPageView> = {
	title: "pages/ExternalAuthPage/AccountExternalAuthPageView",
	component: AccountExternalAuthPageView,
	args: {
		username: "svc-ci",
		externalAuth: MockGithubExternalAuth,
	},
};

export default meta;
type Story = StoryObj<typeof AccountExternalAuthPageView>;

export const Connected: Story = {};

export const ConnectedUnknownAccount: Story = {
	args: {
		externalAuth: {
			...MockGithubExternalAuth,
			display_name: "JFrog",
			user: null,
		},
	},
};

export const NotConnected: Story = {
	args: {
		externalAuth: {
			...MockGithubExternalAuth,
			authenticated: false,
			user: null,
		},
	},
};

export const RefetchError: Story = {
	args: {
		error: mockApiQueryError({ message: "Failed to validate token." }),
	},
};
