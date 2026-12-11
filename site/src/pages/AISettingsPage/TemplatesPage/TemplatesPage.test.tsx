import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type { Organization, Template } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import type { Permissions } from "#/modules/permissions";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockDefaultOrganization,
	MockNoPermissions,
	MockOrganization2,
	MockTemplate,
	MockUserOwner,
	mockApiError,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import TemplatesPage from "./TemplatesPage";

const mockPermissions = vi.hoisted((): { current: Partial<Permissions> } => ({
	current: { updateAnyTemplate: true },
}));
const mockOrganizations = vi.hoisted(
	(): { current: Organization[] | undefined } => ({
		current: undefined,
	}),
);

vi.mock("#/hooks/useAuthenticated", () => ({
	useAuthenticated: () => ({
		user: MockUserOwner,
		permissions: { ...MockNoPermissions, ...mockPermissions.current },
	}),
}));
vi.mock("#/modules/dashboard/useDashboard", () => ({
	useDashboard: () => ({
		organizations: mockOrganizations.current ?? [MockDefaultOrganization],
	}),
}));

const mockSecondTemplate: Template = {
	...MockTemplate,
	id: "second-template",
	name: "second-template",
	display_name: "Second Template",
};

const mockUnauthorizedTemplate: Template = {
	...MockTemplate,
	id: "unauthorized-template",
	name: "unauthorized-template",
	display_name: "Unauthorized Template",
	organization_id: MockOrganization2.id,
	organization_name: MockOrganization2.name,
	organization_display_name: MockOrganization2.display_name,
};

afterEach(() => {
	mockPermissions.current = { updateAnyTemplate: true };
	mockOrganizations.current = undefined;
	vi.restoreAllMocks();
});

const renderTemplatesPage = () => {
	const router = createMemoryRouter(
		[{ path: "/ai/settings/templates", element: <TemplatesPage /> }],
		{ initialEntries: ["/ai/settings/templates"] },
	);
	return renderWithRouter(router);
};

const mockOrgPermissions = (
	permissions: Record<string, boolean> = {
		[`${MockDefaultOrganization.id}.updateTemplates`]: true,
	},
) => vi.spyOn(API, "checkAuthorization").mockResolvedValue(permissions);

describe("TemplatesPage", () => {
	it("filters templates via server-side query", async () => {
		const user = userEvent.setup();
		mockOrgPermissions();
		const getTemplates = vi
			.spyOn(API, "getTemplates")
			.mockImplementation((options) => {
				const query = options && "q" in options ? options.q : "";
				return Promise.resolve(
					query === "Second"
						? [mockSecondTemplate]
						: [MockTemplate, mockSecondTemplate],
				);
			});

		renderTemplatesPage();

		await screen.findByRole("switch", {
			name: "Allow Coder Agents to create workspaces using Test Template in My Organization",
		});
		expect(
			screen.getByRole("switch", {
				name: "Allow Coder Agents to create workspaces using Second Template in My Organization",
			}),
		).toBeChecked();

		await user.type(
			screen.getByRole("combobox", { name: "Search and filter templates…" }),
			"Second",
		);

		await waitFor(() =>
			expect(getTemplates).toHaveBeenCalledWith({ q: "Second" }),
		);
		await waitFor(() =>
			expect(
				screen.queryByRole("switch", {
					name: "Allow Coder Agents to create workspaces using Test Template in My Organization",
				}),
			).toBeNull(),
		);
		expect(
			screen.getByRole("switch", {
				name: "Allow Coder Agents to create workspaces using Second Template in My Organization",
			}),
		).toBeChecked();
	});

	it("handles concurrent toggles, surfaces per-template error, and supports retry", async () => {
		const user = userEvent.setup();
		mockOrgPermissions();
		const first = createDeferred<Template | null>();
		const second = createDeferred<Template | null>();
		const retry = createDeferred<Template | null>();
		let refetchedTemplates: Template[] = [MockTemplate, mockSecondTemplate];
		let mutationCall = 0;

		const updateTemplateMeta = vi
			.spyOn(API, "updateTemplateMeta")
			.mockImplementation(() => {
				mutationCall += 1;
				switch (mutationCall) {
					case 1:
						return first.promise;
					case 2:
						return second.promise;
					case 3:
						return retry.promise;
					default:
						throw new Error(`Unexpected mutation call ${mutationCall}.`);
				}
			});
		const getTemplates = vi
			.spyOn(API, "getTemplates")
			.mockImplementation((options) => {
				const query = options && "q" in options ? options.q : "";
				return Promise.resolve(
					query === "Second"
						? refetchedTemplates.filter(
								(template) => template.id === mockSecondTemplate.id,
							)
						: refetchedTemplates,
				);
			});
		const toastError = vi.spyOn(toast, "error");

		renderTemplatesPage();

		const firstSwitch = await screen.findByRole("switch", {
			name: "Allow Coder Agents to create workspaces using Test Template in My Organization",
		});
		const secondSwitch = screen.getByRole("switch", {
			name: "Allow Coder Agents to create workspaces using Second Template in My Organization",
		});

		await user.click(firstSwitch);
		await user.click(secondSwitch);
		await waitFor(() => expect(firstSwitch).toBeDisabled());
		await waitFor(() => expect(secondSwitch).toBeDisabled());
		expect(updateTemplateMeta).toHaveBeenNthCalledWith(1, MockTemplate.id, {
			agents_allowed: false,
		});
		expect(updateTemplateMeta).toHaveBeenNthCalledWith(
			2,
			mockSecondTemplate.id,
			{ agents_allowed: false },
		);

		refetchedTemplates = [
			MockTemplate,
			{ ...mockSecondTemplate, agents_allowed: false },
		];
		first.reject(mockApiError({ message: "Template access is locked." }));
		second.resolve({ ...mockSecondTemplate, agents_allowed: false });

		await waitFor(() =>
			expect(toastError).toHaveBeenCalledWith(
				"Test Template in My Organization: Template access is locked.",
				expect.objectContaining({ duration: Number.POSITIVE_INFINITY }),
			),
		);
		await waitFor(() => expect(firstSwitch).toBeEnabled());
		await waitFor(() => expect(secondSwitch).toBeEnabled());
		expect(firstSwitch).toBeChecked();
		expect(secondSwitch).not.toBeChecked();

		const filter = screen.getByRole("combobox", {
			name: "Search and filter templates…",
		});
		await user.type(filter, "Second");
		await waitFor(() =>
			expect(getTemplates).toHaveBeenCalledWith({ q: "Second" }),
		);
		await waitFor(() =>
			expect(
				screen.queryByRole("switch", {
					name: "Allow Coder Agents to create workspaces using Test Template in My Organization",
				}),
			).toBeNull(),
		);

		await user.clear(filter);
		const retrySwitch = await screen.findByRole("switch", {
			name: "Allow Coder Agents to create workspaces using Test Template in My Organization",
		});
		await user.click(retrySwitch);
		await waitFor(() => expect(retrySwitch).toBeDisabled());
		expect(updateTemplateMeta).toHaveBeenNthCalledWith(3, MockTemplate.id, {
			agents_allowed: false,
		});

		refetchedTemplates = [
			{ ...MockTemplate, agents_allowed: false },
			{ ...mockSecondTemplate, agents_allowed: false },
		];
		retry.resolve({ ...MockTemplate, agents_allowed: false });
		await waitFor(() => expect(retrySwitch).toBeEnabled());
		await waitFor(() => expect(retrySwitch).not.toBeChecked());
	});

	it("only renders templates from organizations where the user can update templates", async () => {
		mockPermissions.current = {
			updateAnyTemplate: true,
			viewAllUsers: true,
		};
		mockOrganizations.current = [MockDefaultOrganization, MockOrganization2];

		mockOrgPermissions({
			[`${MockDefaultOrganization.id}.updateTemplates`]: true,
			[`${MockOrganization2.id}.updateTemplates`]: false,
		});
		const getTemplates = vi
			.spyOn(API, "getTemplates")
			.mockResolvedValue([MockTemplate, mockUnauthorizedTemplate]);
		vi.spyOn(API, "getUsers").mockResolvedValue({ users: [], count: 0 });

		renderTemplatesPage();

		await screen.findByRole("switch", {
			name: "Allow Coder Agents to create workspaces using Test Template in My Organization",
		});
		await waitFor(() => expect(getTemplates).toHaveBeenCalled());
		expect(
			screen.queryByRole("switch", {
				name: "Allow Coder Agents to create workspaces using Unauthorized Template in My Organization 2",
			}),
		).toBeNull();
	});
});
