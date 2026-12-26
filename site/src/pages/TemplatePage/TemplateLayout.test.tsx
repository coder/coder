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

describe("the Edit with AI entry point", () => {
	const renderLayout = () =>
		renderWithAuth(<TemplateLayout />, {
			path: "/templates/:template",
			route: `/templates/${MockTemplate.name}`,
		});

	it("does not ask about template writing while the experiment is off", async () => {
		const readiness = vi.spyOn(API.experimental, "getTemplateWritingReadiness");
		renderLayout();

		await screen.findByRole("link", { name: "Source code" });

		expect(readiness).not.toHaveBeenCalled();
		expect(
			screen.queryByRole("link", { name: "Edit with AI" }),
		).not.toBeInTheDocument();
	});

	it("is left out when template writing is turned off", async () => {
		vi.spyOn(API, "getExperiments").mockResolvedValue(["ai-template-writing"]);
		const readiness = vi
			.spyOn(API.experimental, "getTemplateWritingReadiness")
			.mockResolvedValue({ ready: false, reason: "disabled", can_fix: false });
		renderLayout();

		await screen.findByRole("link", { name: "Source code" });
		await waitFor(() =>
			expect(readiness).toHaveBeenCalledWith(
				MockTemplate.id,
				expect.anything(),
			),
		);

		await waitFor(() =>
			expect(
				screen.queryByRole("link", { name: "Edit with AI" }),
			).not.toBeInTheDocument(),
		);
	});

	it.each([
		[
			"a session cannot start for another reason",
			{ ready: false, reason: "no_model", can_fix: false } as const,
		],
		["a session can start", { ready: true, can_fix: false } as const],
	])("is offered when %s", async (_, readiness) => {
		vi.spyOn(API, "getExperiments").mockResolvedValue(["ai-template-writing"]);
		vi.spyOn(API.experimental, "getTemplateWritingReadiness").mockResolvedValue(
			readiness,
		);
		renderLayout();

		expect(
			await screen.findByRole("link", { name: "Edit with AI" }),
		).toBeInTheDocument();
	});

	it("is offered when the readiness request fails, so the page can explain", async () => {
		vi.spyOn(API, "getExperiments").mockResolvedValue(["ai-template-writing"]);
		vi.spyOn(API.experimental, "getTemplateWritingReadiness").mockRejectedValue(
			new Error("unavailable"),
		);
		renderLayout();

		expect(
			await screen.findByRole("link", { name: "Edit with AI" }),
		).toBeInTheDocument();
	});
});
