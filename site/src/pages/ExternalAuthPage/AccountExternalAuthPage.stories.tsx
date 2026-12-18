import type { Meta, StoryObj } from "@storybook/react-vite";
import { spyOn, userEvent, within } from "storybook/test";
import { reactRouterParameters } from "storybook-addon-remix-react-router";
import { API } from "#/api/api";
import { userExternalAuthProviderKey } from "#/api/queries/externalAuth";
import { MockGithubExternalAuth, mockApiError } from "#/testHelpers/entities";
import AccountExternalAuthPage from "./AccountExternalAuthPage";

const provider = "github";
const username = "svc-ci";

const meta: Meta<typeof AccountExternalAuthPage> = {
	title: "pages/ExternalAuthPage/AccountExternalAuthPage",
	component: AccountExternalAuthPage,
	parameters: {
		reactRouter: reactRouterParameters({
			location: { pathParams: { provider, user: username } },
			routing: { path: "/external-auth/:provider/users/:user" },
		}),
	},
};

export default meta;
type Story = StoryObj<typeof AccountExternalAuthPage>;

export const LoadError: Story = {
	beforeEach: () => {
		spyOn(API, "getUserExternalAuthProvider").mockRejectedValue(
			mockApiError({ message: "Forbidden." }),
		);
	},
};

export const ConfirmUnlink: Story = {
	parameters: {
		queries: [
			{
				key: userExternalAuthProviderKey(username, provider),
				data: MockGithubExternalAuth,
			},
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("button", { name: "Unlink" }),
		);
	},
};

export const ConfirmUnlinkWithoutRevocation: Story = {
	parameters: {
		queries: [
			{
				key: userExternalAuthProviderKey(username, provider),
				data: {
					...MockGithubExternalAuth,
					display_name: "JFrog",
					user: null,
					supports_revocation: false,
				},
			},
		],
	},
	play: ConfirmUnlink.play,
};
