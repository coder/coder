import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { API } from "#/api/api";
import type { AuthorizationRequest, Foundation } from "#/api/typesGenerated";
import { MockTemplate } from "#/testHelpers/entities";
import {
	MockAttachedTemplate,
	MockFoundation,
	MockNetworkFoundation,
} from "#/testHelpers/foundations";
import { renderWithTemplateSettingsLayout } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import TemplateFoundationPage from "./TemplateFoundationPage";

const mockFoundationWithSameOutputs: Foundation = {
	...MockNetworkFoundation,
	outputs: MockFoundation.outputs,
};

const mockFoundationWithoutToken: Foundation = {
	...MockNetworkFoundation,
	outputs: MockFoundation.outputs?.filter(
		(output) => output.name !== "registry_token",
	),
};

const renderPage = (foundations: Foundation[]) => {
	server.use(
		http.get("/api/v2/experiments", () => HttpResponse.json(["foundations"])),
		http.post<never, AuthorizationRequest>(
			"/api/v2/authcheck",
			async ({ request }) => {
				const { checks } = await request.json();
				return HttpResponse.json(
					Object.fromEntries(Object.keys(checks).map((name) => [name, true])),
				);
			},
		),
	);
	vi.spyOn(API, "getTemplateByName").mockResolvedValue(MockAttachedTemplate);
	vi.spyOn(API.experimental, "getFoundations").mockImplementation(
		async (organization) =>
			organization === MockTemplate.organization_name ? foundations : [],
	);
	vi.spyOn(API.experimental, "getFoundation").mockImplementation(
		async (organization, id) => {
			const foundation = foundations.find((f) => f.id === id);
			if (organization !== MockTemplate.organization_name || !foundation) {
				throw new Error(`No foundation ${id} in ${organization}`);
			}
			return foundation;
		},
	);

	renderWithTemplateSettingsLayout(<TemplateFoundationPage />, {
		route: `/templates/${MockTemplate.name}/settings/foundation`,
		path: "/templates/:template/settings/foundation",
	});
};

const chooseFoundationAndSave = async (name: string) => {
	const user = userEvent.setup();
	await user.click(await screen.findByRole("combobox", { name: "Foundation" }));
	await user.click(await screen.findByRole("option", { name }));
	const save = screen.getByRole("button", { name: "Save" });
	await waitFor(() => expect(save).toBeEnabled());
	await user.click(save);
};

const clickDetach = async () => {
	const user = userEvent.setup();
	const detach = await screen.findByRole("button", { name: "Detach" });
	await waitFor(() => expect(detach).toBeEnabled());
	await user.click(detach);
};

const listedOutputs = async () => {
	const dialog = await screen.findByRole("dialog");
	return within(dialog)
		.getAllByRole("listitem")
		.map((item) => item.textContent);
};

const confirmInDialog = async (name: string) => {
	const dialog = await screen.findByRole("dialog");
	await userEvent.setup().click(within(dialog).getByRole("button", { name }));
};

const expectFoundationSelectFocused = () =>
	waitFor(() =>
		expect(screen.getByRole("combobox", { name: "Foundation" })).toHaveFocus(),
	);

describe("TemplateFoundationPage", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("asks before a switch that drops outputs, sends force, then focuses the select", async () => {
		const update = vi
			.spyOn(API.experimental, "updateTemplateFoundation")
			.mockResolvedValue({
				...MockAttachedTemplate,
				foundation_id: mockFoundationWithoutToken.id,
			});
		renderPage([MockFoundation, mockFoundationWithoutToken]);

		await chooseFoundationAndSave(mockFoundationWithoutToken.name);
		expect(update).not.toHaveBeenCalled();
		expect(await listedOutputs()).toEqual(["registry_token"]);
		await confirmInDialog("Switch");

		await waitFor(() =>
			expect(update).toHaveBeenCalledWith(MockAttachedTemplate.id, {
				foundation_id: mockFoundationWithoutToken.id,
				force: true,
			}),
		);
		await expectFoundationSelectFocused();
	});

	it("sends no force for a switch that drops no output", async () => {
		const update = vi
			.spyOn(API.experimental, "updateTemplateFoundation")
			.mockResolvedValue({
				...MockAttachedTemplate,
				foundation_id: mockFoundationWithSameOutputs.id,
			});
		renderPage([MockFoundation, mockFoundationWithSameOutputs]);

		await chooseFoundationAndSave(mockFoundationWithSameOutputs.name);

		await waitFor(() =>
			expect(update).toHaveBeenCalledWith(MockAttachedTemplate.id, {
				foundation_id: mockFoundationWithSameOutputs.id,
			}),
		);
	});

	it("asks before a detach that drops outputs, sends force, then focuses the select", async () => {
		const detach = vi
			.spyOn(API.experimental, "deleteTemplateFoundation")
			.mockImplementation(async () => {
				vi.mocked(API.getTemplateByName).mockResolvedValue(MockTemplate);
				return MockTemplate;
			});
		renderPage([MockFoundation]);

		await clickDetach();
		expect(detach).not.toHaveBeenCalled();
		expect(await listedOutputs()).toEqual([
			"cluster_endpoint",
			"namespace",
			"registry_token",
		]);
		await confirmInDialog("Detach");

		await waitFor(() =>
			expect(detach).toHaveBeenCalledWith(MockAttachedTemplate.id, {
				force: true,
			}),
		);
		await expectFoundationSelectFocused();
	});

	it("sends no force for a detach that drops no output", async () => {
		const detach = vi
			.spyOn(API.experimental, "deleteTemplateFoundation")
			.mockResolvedValue(MockTemplate);
		renderPage([{ ...MockFoundation, outputs: [] }]);

		await clickDetach();

		await waitFor(() =>
			expect(detach).toHaveBeenCalledWith(MockAttachedTemplate.id, {}),
		);
	});
});
