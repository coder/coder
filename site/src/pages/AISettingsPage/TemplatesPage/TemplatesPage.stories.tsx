import type { Meta, StoryObj } from "@storybook/react-vite";
import {
	expect,
	screen,
	spyOn,
	userEvent,
	waitFor,
	waitForElementToBeRemoved,
	within,
} from "storybook/test";
import { API } from "#/api/api";
import { organizationsPermissions } from "#/api/queries/organizations";
import { getTemplatesQueryKey } from "#/api/queries/templates";
import type { Template } from "#/api/typesGenerated";
import { createDeferred, type Deferred } from "#/testHelpers/deferred";
import {
	MockDefaultOrganization,
	MockOrganizationPermissions,
	MockSecondTemplate,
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

type ToggleDeferreds = {
	first: Deferred<Template | null>;
	second: Deferred<Template | null>;
	retry: Deferred<Template | null>;
};

let toggleDeferreds: ToggleDeferreds | undefined;
let refetchedTemplates: Template[] = [];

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

export const ConcurrentToggles: Story = {
	parameters: {
		queries: [
			{
				key: getTemplatesQueryKey({ q: "" }),
				data: [MockTemplate, MockSecondTemplate],
			},
			{
				key: organizationsPermissions([MockDefaultOrganization.id]).queryKey,
				data: {
					[MockDefaultOrganization.id]: MockOrganizationPermissions,
				},
			},
		],
	},
	beforeEach: () => {
		toggleDeferreds = {
			first: createDeferred<Template | null>(),
			second: createDeferred<Template | null>(),
			retry: createDeferred<Template | null>(),
		};
		refetchedTemplates = [MockTemplate, MockSecondTemplate];
		let mutationCall = 0;
		spyOn(API, "updateTemplateMeta").mockImplementation(() => {
			mutationCall += 1;
			if (!toggleDeferreds) {
				throw new Error("Toggle deferreds were not initialized.");
			}
			switch (mutationCall) {
				case 1:
					return toggleDeferreds.first.promise;
				case 2:
					return toggleDeferreds.second.promise;
				case 3:
					return toggleDeferreds.retry.promise;
				default:
					throw new Error(`Unexpected mutation call ${mutationCall}.`);
			}
		});
		spyOn(API, "getTemplates").mockImplementation((options) => {
			const query = options && "q" in options ? options.q : "";
			return Promise.resolve(
				query === "Second"
					? refetchedTemplates.filter(
							(template) => template.id === MockSecondTemplate.id,
						)
					: refetchedTemplates,
			);
		});
	},
	play: async ({ canvasElement }) => {
		const deferreds = toggleDeferreds;
		if (!deferreds) {
			throw new Error("Toggle deferreds were not initialized.");
		}
		const canvas = within(canvasElement);
		const user = userEvent.setup();
		const firstSwitchName =
			"Allow Coder Agents to create workspaces using Test Template in My Organization";
		const firstSwitch = await canvas.findByRole("switch", {
			name: firstSwitchName,
		});
		const secondSwitchName =
			"Allow Coder Agents to create workspaces using Second Template in My Organization";
		const secondSwitch = canvas.getByRole("switch", { name: secondSwitchName });
		await user.click(firstSwitch);
		await user.click(secondSwitch);

		refetchedTemplates = [
			MockTemplate,
			{ ...MockSecondTemplate, agents_allowed: false },
		];
		deferreds.first.reject(
			mockApiError({ message: "Template access is locked." }),
		);
		deferreds.second.resolve({ ...MockSecondTemplate, agents_allowed: false });

		await screen.findByText(
			"Test Template in My Organization: Template access is locked.",
		);

		const filter = canvas.getByRole("combobox", {
			name: "Search and filter templates…",
		});
		await user.type(filter, "Second");
		if (canvas.queryByRole("switch", { name: firstSwitchName })) {
			await waitForElementToBeRemoved(() =>
				canvas.queryByRole("switch", { name: firstSwitchName }),
			);
		}

		await canvas.findByRole("switch", {
			name: secondSwitchName,
			checked: false,
		});
		await user.clear(filter);
		await user.keyboard("{Escape}");
		const retrySwitch = await canvas.findByRole("switch", {
			name: firstSwitchName,
		});
		await user.click(retrySwitch);

		refetchedTemplates = [
			{ ...MockTemplate, agents_allowed: false },
			{ ...MockSecondTemplate, agents_allowed: false },
		];
		deferreds.retry.resolve({ ...MockTemplate, agents_allowed: false });
		await canvas.findByRole("switch", {
			name: firstSwitchName,
			checked: false,
		});
	},
};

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
