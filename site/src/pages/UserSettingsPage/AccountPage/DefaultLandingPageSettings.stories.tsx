import type { Meta, StoryObj } from "@storybook/react-vite";
import { useQuery } from "react-query";
import { screen, spyOn, userEvent, within } from "storybook/test";
import { API } from "#/api/api";
import { preferenceSettings, preferenceSettingsKey } from "#/api/queries/users";
import type { UserPreferenceSettings } from "#/api/typesGenerated";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockUserPreferenceSettings,
	mockApiError,
} from "#/testHelpers/entities";
import { DefaultLandingPageSettings } from "./DefaultLandingPageSettings";

const meta = {
	title: "pages/UserSettingsPage/DefaultLandingPageSettings",
	component: DefaultLandingPageSettings,
	decorators: [
		(Story) => (
			<div className="w-full max-w-3xl">
				<Story />
			</div>
		),
	],
	parameters: { layout: "padded" },
} satisfies Meta<typeof DefaultLandingPageSettings>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Workspaces: Story = {
	parameters: {
		queries: [{ key: preferenceSettingsKey, data: MockUserPreferenceSettings }],
	},
};

export const OptionsOpen: Story = {
	parameters: {
		queries: [{ key: preferenceSettingsKey, data: MockUserPreferenceSettings }],
	},
	play: async ({ canvasElement }) => {
		const user = userEvent.setup();
		await user.click(
			await within(canvasElement).findByRole("combobox", {
				name: "Default landing page",
			}),
		);
		await user.keyboard("{ArrowDown}");
	},
};

export const Loading: Story = {
	beforeEach: () => {
		const request = spyOn(API, "getUserPreferenceSettings").mockReturnValue(
			createDeferred<UserPreferenceSettings>().promise,
		);
		return () => request.mockRestore();
	},
};

export const Refetching: Story = {
	parameters: {
		queries: [{ key: preferenceSettingsKey, data: MockUserPreferenceSettings }],
	},
	decorators: [
		(Story) => {
			useQuery({ ...preferenceSettings(), refetchOnMount: "always" });
			return <Story />;
		},
	],
	beforeEach: () => {
		const request = spyOn(API, "getUserPreferenceSettings").mockReturnValue(
			createDeferred<UserPreferenceSettings>().promise,
		);
		return () => request.mockRestore();
	},
	play: async ({ canvasElement }) => {
		await within(canvasElement).findByText("Loading default landing page");
	},
};

export const Saving: Story = {
	parameters: {
		queries: [{ key: preferenceSettingsKey, data: MockUserPreferenceSettings }],
	},
	beforeEach: () => {
		const request = spyOn(API, "updateUserPreferenceSettings").mockReturnValue(
			createDeferred<UserPreferenceSettings>().promise,
		);
		return () => request.mockRestore();
	},
	play: async ({ canvasElement }) => {
		const user = userEvent.setup();
		await user.click(
			await within(canvasElement).findByRole("combobox", {
				name: "Default landing page",
			}),
		);
		await user.click(await screen.findByRole("option", { name: "Agents" }));
	},
};

export const SaveError: Story = {
	parameters: {
		queries: [{ key: preferenceSettingsKey, data: MockUserPreferenceSettings }],
	},
	beforeEach: () => {
		const request = spyOn(
			API,
			"updateUserPreferenceSettings",
		).mockRejectedValue(
			mockApiError({ message: "Unable to save your default landing page." }),
		);
		return () => request.mockRestore();
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const user = userEvent.setup();
		await user.click(
			await canvas.findByRole("combobox", { name: "Default landing page" }),
		);
		await user.click(await screen.findByRole("option", { name: "Agents" }));
		await canvas.findByText("Unable to save your default landing page.");
	},
};
