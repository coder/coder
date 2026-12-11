import type { Meta, StoryObj } from "@storybook/react-vite";
import {
	expect,
	screen,
	spyOn,
	userEvent,
	waitFor,
	within,
} from "storybook/test";
import { API } from "#/api/api";
import { organizationsPermissions } from "#/api/queries/organizations";
import { getTemplatesQueryKey } from "#/api/queries/templates";
import {
	MockDefaultOrganization,
	MockOrganizationPermissions,
	MockTemplate,
	MockUserOwner,
	mockApiError,
} from "#/testHelpers/entities";
import {
	withAuthProvider,
	withDashboardProvider,
	withToaster,
} from "#/testHelpers/storybook";
import TemplatesPage from "./TemplatesPage";

const meta = {
	title: "pages/AISettingsPage/TemplatesPage/TemplatesPage",
	component: TemplatesPage,
	decorators: [withToaster, withAuthProvider, withDashboardProvider],
	parameters: {
		layout: "fullscreen",
		user: MockUserOwner,
		permissions: {
			updateAnyTemplate: true,
		},
		queries: [
			{
				key: getTemplatesQueryKey({ q: "" }),
				data: [MockTemplate],
			},
			{
				key: organizationsPermissions([MockDefaultOrganization.id]).queryKey,
				data: {
					[MockDefaultOrganization.id]: MockOrganizationPermissions,
				},
			},
		],
	},
} satisfies Meta<typeof TemplatesPage>;

export default meta;
type Story = StoryObj<typeof meta>;

export const DisplaysFallbackMutationError: Story = {
	beforeEach: () => {
		spyOn(API, "updateTemplateMeta").mockRejectedValue({});
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);
		const templateSwitch = await canvas.findByRole("switch", {
			name: "Allow Coder Agents to create workspaces using Test Template in My Organization",
		});

		await userEvent.click(templateSwitch);

		const errorToast = await body.findByText(
			"Test Template in My Organization: Failed to update whether Coder Agents can create workspaces.",
		);
		await waitFor(() => expect(errorToast).toBeVisible());
		expect(API.updateTemplateMeta).toHaveBeenCalledWith(MockTemplate.id, {
			agents_allowed: false,
		});
		await waitFor(() => expect(templateSwitch).toBeEnabled());
		expect(templateSwitch).toBeChecked();
	},
};

export const PermissionsRetryRecovers: Story = {
	parameters: {
		queries: [],
	},
	beforeEach: () => {
		const checkAuthorization = spyOn(API, "checkAuthorization");
		checkAuthorization
			.mockRejectedValueOnce(
				mockApiError({ message: "Failed to load organization permissions." }),
			)
			.mockImplementation(async ({ checks }) =>
				Object.fromEntries(
					Object.keys(checks).map((key) => [
						key,
						key.endsWith(".updateTemplates"),
					]),
				),
			);
		spyOn(API, "getTemplates").mockResolvedValue([MockTemplate]);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		expect(await canvas.findByText("Failed to load templates.")).toBeVisible();
		expect(API.getTemplates).not.toHaveBeenCalled();

		await userEvent.click(canvas.getByRole("button", { name: "Retry" }));

		expect(await canvas.findByText("Test Template")).toBeVisible();
		await waitFor(() =>
			expect(API.checkAuthorization).toHaveBeenCalledTimes(2),
		);
		await waitFor(() => expect(API.getTemplates).toHaveBeenCalled());
	},
};

export const FetchesWhenAllowed: Story = {
	parameters: {
		permissions: {
			updateAnyTemplate: true,
			viewAllUsers: true,
		},
		queries: [
			{
				key: organizationsPermissions([MockDefaultOrganization.id]).queryKey,
				data: {
					[MockDefaultOrganization.id]: MockOrganizationPermissions,
				},
			},
		],
	},
	beforeEach: () => {
		spyOn(API, "getTemplates").mockResolvedValue([MockTemplate]);
		spyOn(API, "getUsers").mockResolvedValue({
			users: [MockUserOwner],
			count: 1,
		});
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button", { name: "Filters" }));
		await userEvent.hover(
			await screen.findByRole("option", {
				name: "Author",
			}),
		);
		await screen.findByRole("button", {
			name: `${MockUserOwner.username} (you)`,
		});
	},
};

export const NoUpdateTemplatesPermission: Story = {
	parameters: {
		permissions: {
			updateAnyTemplate: false,
		},
	},
};
