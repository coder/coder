import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { API } from "#/api/api";
import { template, templateByName } from "#/api/queries/templates";
import type { AuthorizationRequest, Template } from "#/api/typesGenerated";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockOrganization,
	MockOrganization2,
	MockTemplate,
	MockTemplateVersion,
	MockTemplateVersion2,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { TemplateLayout } from "./TemplateLayout";
import TemplateResourcesPage from "./TemplateResourcesPage/TemplateResourcesPage";

beforeEach(() => {
	vi.spyOn(API, "getOrganizations").mockResolvedValue([
		MockOrganization,
		MockOrganization2,
	]);
	server.use(
		http.post<never, AuthorizationRequest>(
			"/api/v2/authcheck",
			async ({ request }) => {
				const { checks } = await request.json();
				return HttpResponse.json(
					Object.fromEntries(Object.keys(checks).map((key) => [key, true])),
				);
			},
		),
	);
});

afterEach(() => {
	vi.restoreAllMocks();
});

test("isolates same-named templates during organization changes and history navigation", async () => {
	const mockResearchTemplate: Template = {
		...MockTemplate,
		id: "research-development",
		name: "development",
		organization_id: MockOrganization.id,
		organization_name: "research",
	};
	const mockPlatformTemplate: Template = {
		...mockResearchTemplate,
		id: "platform-development",
		organization_id: MockOrganization2.id,
		organization_name: "platform",
		active_version_id: MockTemplateVersion2.id,
	};
	const platformRequest = createDeferred<Template>();
	const getTemplate = vi
		.spyOn(API, "getTemplateByName")
		.mockResolvedValueOnce(mockResearchTemplate)
		.mockReturnValueOnce(platformRequest.promise);
	vi.spyOn(API, "getTemplateVersion")
		.mockResolvedValueOnce({
			...MockTemplateVersion,
			template_id: mockResearchTemplate.id,
		})
		.mockResolvedValueOnce({
			...MockTemplateVersion2,
			template_id: mockPlatformTemplate.id,
		});
	const getResources = vi
		.spyOn(API, "getTemplateVersionResources")
		.mockResolvedValue([]);
	const user = userEvent.setup();
	const { queryClient, router } = renderWithAuth(
		<TemplateLayout>
			<TemplateResourcesPage />
		</TemplateLayout>,
		{
			path: "/templates/:organization/:template/resources",
			route: "/templates/research/development/resources",
			extraRoutes: [
				{ path: "/templates/:organization/:template/workspace", element: null },
			],
		},
	);
	queryClient.setDefaultOptions({
		queries: {
			...queryClient.getDefaultOptions().queries,
			staleTime: Number.POSITIVE_INFINITY,
			gcTime: Number.POSITIVE_INFINITY,
		},
	});
	await waitFor(() =>
		expect(getResources).toHaveBeenCalledWith(MockTemplateVersion.id),
	);

	await act(() => router.navigate("/templates/platform/development/resources"));
	await waitFor(() =>
		expect(getTemplate).toHaveBeenLastCalledWith("platform", "development"),
	);

	// A leftover action must not navigate to the previous organization's template.
	const staleCreateWorkspace = screen.queryByRole("link", {
		name: "Create workspace",
	});
	if (staleCreateWorkspace) {
		await user.click(staleCreateWorkspace);
	}
	expect(router.state.location.pathname).toBe(
		"/templates/platform/development/resources",
	);

	await act(() => platformRequest.resolve(mockPlatformTemplate));
	await waitFor(() =>
		expect(getResources).toHaveBeenLastCalledWith(MockTemplateVersion2.id),
	);
	await user.click(
		await screen.findByRole("link", { name: "Create workspace" }),
	);
	expect(router.state.location.pathname).toBe(
		"/templates/platform/development/workspace",
	);

	await act(() => router.navigate(-1));
	await act(() => router.navigate(-1));
	await user.click(
		await screen.findByRole("link", { name: "Create workspace" }),
	);
	expect(router.state.location.pathname).toBe(
		"/templates/research/development/workspace",
	);
	expect(getTemplate).toHaveBeenCalledTimes(2);
});

test("keeps layout data separate from cached template queries on default-organization routes", async () => {
	const getTemplate = vi.spyOn(API, "getTemplateByName");
	const user = userEvent.setup();
	const { queryClient, router } = renderWithAuth(<TemplateLayout />, {
		path: "/templates/:template",
		route: `/templates/${MockTemplate.name}`,
		extraRoutes: [
			{ path: "/templates/:organization/:template/workspace", element: null },
		],
	});
	queryClient.setDefaultOptions({
		queries: {
			...queryClient.getDefaultOptions().queries,
			staleTime: Number.POSITIVE_INFINITY,
			gcTime: Number.POSITIVE_INFINITY,
		},
	});
	const byName = templateByName("default", MockTemplate.name);
	const byID = template(MockTemplate.id);
	queryClient.setQueryData(byName.queryKey, MockTemplate);
	queryClient.setQueryData(byID.queryKey, MockTemplate);

	await user.click(
		await screen.findByRole("link", { name: "Create workspace" }),
	);
	expect(router.state.location.pathname).toBe(
		`/templates/${MockTemplate.organization_name}/${MockTemplate.name}/workspace`,
	);
	expect(getTemplate).toHaveBeenCalledWith("default", MockTemplate.name);
	expect(queryClient.getQueryData(byName.queryKey)).toEqual(MockTemplate);
	expect(queryClient.getQueryData(byID.queryKey)).toEqual(MockTemplate);
});
