import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { chatModels } from "#/api/queries/chats";
import { organizationsPermissions } from "#/api/queries/organizations";
import {
	MockDefaultOrganization,
	MockOrganization2,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import AddModelPage from "./AddModelPage/AddModelPage";
import ModelsPage from "./ModelsPage";
import OrganizationModelsLayout from "./OrganizationModelsLayout";

vi.mock("#/modules/dashboard/useDashboard", () => ({
	useDashboard: () => ({
		organizations: [MockDefaultOrganization, MockOrganization2],
		showOrganizations: true,
	}),
}));

const createQueryClient = () =>
	new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});

const renderLayout = (queryClient: QueryClient, initialEntry: string) => {
	const router = createMemoryRouter(
		[
			{
				path: "/ai/settings/models",
				element: <OrganizationModelsLayout />,
				children: [
					{ index: true, element: <ModelsPage /> },
					{ path: "add", element: <AddModelPage /> },
				],
			},
		],
		{ initialEntries: [initialEntry] },
	);

	return render(
		<QueryClientProvider client={queryClient}>
			<RouterProvider router={router} />
		</QueryClientProvider>,
	);
};

afterEach(() => {
	vi.restoreAllMocks();
});

describe("OrganizationModelsLayout", () => {
	it("denies AddModelPage without calling createChatModel when requested org is missing", async () => {
		const createChatModel = vi.spyOn(API.experimental, "createChatModel");
		const queryClient = createQueryClient();
		queryClient.setQueryData(chatModels(MockDefaultOrganization.id).queryKey, {
			models: [],
			providers: [],
			unsupported_providers: [],
		});
		queryClient.setQueryData(chatModels(MockOrganization2.id).queryKey, {
			models: [],
			providers: [],
			unsupported_providers: [],
		});
		queryClient.setQueryData(
			organizationsPermissions([
				MockDefaultOrganization.id,
				MockOrganization2.id,
			]).queryKey,
			{
				[MockDefaultOrganization.id]: MockOrganizationPermissions,
				[MockOrganization2.id]: MockOrganizationPermissions,
			},
		);
		queryClient.setQueryData(
			organizationsPermissions([MockDefaultOrganization.id]).queryKey,
			{
				[MockDefaultOrganization.id]: MockOrganizationPermissions,
			},
		);

		renderLayout(queryClient, "/ai/settings/models/add?org=missing");

		await screen.findByRole("heading", {
			name: "You don't have permission to view this page",
		});
		expect(
			screen.queryByRole("heading", { name: /add an? .* model/i }),
		).toBeNull();
		expect(createChatModel).not.toHaveBeenCalled();

		queryClient.clear();
	});

	it("shows a loader instead of permission denied while organization permissions are pending", async () => {
		vi.spyOn(API, "checkAuthorization").mockReturnValue(
			new Promise(() => undefined),
		);
		const queryClient = createQueryClient();
		queryClient.setQueryData(chatModels(MockDefaultOrganization.id).queryKey, {
			models: [],
			providers: [],
			unsupported_providers: [],
		});
		queryClient.setQueryData(chatModels(MockOrganization2.id).queryKey, {
			models: [],
			providers: [],
			unsupported_providers: [],
		});

		renderLayout(
			queryClient,
			`/ai/settings/models?org=${MockDefaultOrganization.name}`,
		);

		await screen.findByRole("status");
		expect(
			screen.queryByRole("heading", {
				name: "You don't have permission to view this page",
			}),
		).toBeNull();

		queryClient.clear();
	});
});
