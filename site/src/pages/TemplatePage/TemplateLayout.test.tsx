import { act, screen, waitFor } from "@testing-library/react";
import { API } from "#/api/api";
import { template, templateByName } from "#/api/queries/templates";
import { MockTemplate } from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { TemplateLayout } from "./TemplateLayout";

afterEach(() => {
	vi.restoreAllMocks();
});

test("fetches the same-named template when the organization changes", async () => {
	const getTemplate = vi.spyOn(API, "getTemplateByName");
	const { router } = renderWithAuth(<TemplateLayout />, {
		path: "/templates/:organization/:template",
		route: `/templates/research/${MockTemplate.name}`,
	});
	await screen.findByRole("link", { name: "Source code" });
	expect(getTemplate).toHaveBeenCalledWith("research", MockTemplate.name);

	await act(() => router.navigate(`/templates/platform/${MockTemplate.name}`));
	await waitFor(() =>
		expect(getTemplate).toHaveBeenLastCalledWith("platform", MockTemplate.name),
	);
});

test.each([
	["by name", templateByName("default", MockTemplate.name)],
	["by ID", template(MockTemplate.id)],
])("keeps layout data separate from templates cached %s", async (_, query) => {
	const getVersion = vi.spyOn(API, "getTemplateVersion");
	const { queryClient } = renderWithAuth(<TemplateLayout />, {
		path: "/templates/:template",
		route: `/templates/${MockTemplate.name}`,
	});
	queryClient.setQueryDefaults(query.queryKey, {
		staleTime: Number.POSITIVE_INFINITY,
		gcTime: Number.POSITIVE_INFINITY,
	});
	queryClient.setQueryData(query.queryKey, MockTemplate);

	await screen.findByRole("link", { name: "Source code" });
	expect(getVersion).toHaveBeenCalledWith(MockTemplate.active_version_id);
	expect(queryClient.getQueryData(query.queryKey)).toEqual(MockTemplate);
});
