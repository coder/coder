import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import type {
	Template,
	UpdateTemplateFoundationRequest,
} from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { mockAuthorizationChecks } from "#/testHelpers/authorization";
import {
	MockFoundation,
	MockFoundationEdge,
	MockTemplate,
	MockTemplateWithFoundation,
} from "#/testHelpers/entities";
import {
	renderWithTemplateSettingsLayout,
	waitForLoaderToBeRemoved,
} from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import TemplateFoundationPage from "./TemplateFoundationPage";

type FoundationRequest =
	| { method: "PUT"; templateId: string; body: UpdateTemplateFoundationRequest }
	| { method: "DELETE"; templateId: string };

/**
 * Serves the template and the organization's foundations, and records the
 * requests that change the template's foundation. The template reflects each
 * change, as the server's would.
 */
const setup = (template: Template) => {
	let current = template;
	const requests: FoundationRequest[] = [];
	server.use(
		http.get("/api/v2/experiments", () => HttpResponse.json(["foundations"])),
		http.get("/api/v2/organizations/:organization/templates/:template", () =>
			HttpResponse.json(current),
		),
		http.get("/api/experimental/organizations/:organization/foundations", () =>
			HttpResponse.json([MockFoundation, MockFoundationEdge]),
		),
		http.put(
			"/api/experimental/templates/:templateId/foundation",
			async ({ request, params }) => {
				const body = (await request.json()) as UpdateTemplateFoundationRequest;
				requests.push({
					method: "PUT",
					templateId: String(params.templateId),
					body,
				});
				current = { ...current, foundation_id: body.foundation_id };
				return HttpResponse.json(current);
			},
		),
		http.delete(
			"/api/experimental/templates/:templateId/foundation",
			({ params }) => {
				requests.push({
					method: "DELETE",
					templateId: String(params.templateId),
				});
				current = { ...current, foundation_id: undefined };
				return HttpResponse.json(current);
			},
		),
	);
	return requests;
};

const renderPage = async () => {
	renderWithTemplateSettingsLayout(<TemplateFoundationPage />, {
		route: `/templates/${MockTemplate.name}/settings/foundation`,
		path: "/templates/:template/settings/foundation",
	});
	await waitForLoaderToBeRemoved();
};

const selectFoundation = async (
	user: ReturnType<typeof userEvent.setup>,
	name: string,
) => {
	await user.click(await screen.findByRole("combobox", { name: "Foundation" }));
	await user.click(await screen.findByRole("option", { name }));
};

describe("TemplateFoundationPage", () => {
	beforeEach(() => {
		vi.spyOn(toast, "success");
	});

	it("attaches the template to the selected foundation", async () => {
		mockAuthorizationChecks(() => true);
		const requests = setup(MockTemplate);
		const user = userEvent.setup();
		await renderPage();

		await selectFoundation(user, MockFoundation.display_name);
		await user.click(screen.getByRole("button", { name: "Attach" }));

		await waitFor(() => expect(requests).toHaveLength(1));
		expect(requests[0]).toEqual({
			method: "PUT",
			templateId: MockTemplate.id,
			body: { foundation_id: MockFoundation.id },
		});
		await waitFor(() =>
			expect(toast.success).toHaveBeenCalledWith(
				`Attached the template to ${MockFoundation.display_name}.`,
			),
		);
	});

	it("switches foundations after comparing their outputs", async () => {
		mockAuthorizationChecks(() => true);
		const requests = setup(MockTemplateWithFoundation);
		const user = userEvent.setup();
		await renderPage();

		await selectFoundation(user, MockFoundationEdge.display_name);
		await user.click(screen.getByRole("button", { name: "Switch…" }));

		const dialog = await screen.findByRole("dialog");
		expect(requests).toHaveLength(0);

		await user.click(
			within(dialog).getByRole("button", { name: "Switch foundation" }),
		);

		await waitFor(() => expect(requests).toHaveLength(1));
		expect(requests[0]).toEqual({
			method: "PUT",
			templateId: MockTemplate.id,
			body: { foundation_id: MockFoundationEdge.id },
		});
		// The refetched template makes the target current while the switch
		// finishes, which must not drop its success handling.
		await waitFor(() =>
			expect(toast.success).toHaveBeenCalledWith(
				`Switched the template to ${MockFoundationEdge.display_name}.`,
			),
		);
	});

	it("detaches the template after confirmation", async () => {
		mockAuthorizationChecks(() => true);
		const requests = setup(MockTemplateWithFoundation);
		const user = userEvent.setup();
		await renderPage();

		await user.click(await screen.findByRole("button", { name: "Detach…" }));
		const dialog = await screen.findByRole("dialog");
		expect(requests).toHaveLength(0);
		await user.click(within(dialog).getByRole("button", { name: "Detach" }));

		await waitFor(() => expect(requests).toHaveLength(1));
		expect(requests[0]).toEqual({
			method: "DELETE",
			templateId: MockTemplate.id,
		});
		await waitFor(() =>
			expect(toast.success).toHaveBeenCalledWith(
				`Detached the template from ${MockFoundation.display_name}.`,
			),
		);
	});
});
