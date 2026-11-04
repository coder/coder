import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import type { CreateFoundationRequest } from "#/api/typesGenerated";
import { mockAuthorizationChecks } from "#/testHelpers/authorization";
import {
	MockDefaultOrganization,
	MockFoundationNeverApplied,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import CreateFoundationPage from "./CreateFoundationPage";

const captureCreateRequests = () => {
	const requests: { organization: string; body: CreateFoundationRequest }[] =
		[];
	server.use(
		http.post(
			"/api/experimental/organizations/:organization/foundations",
			async ({ request, params }) => {
				const body = (await request.json()) as CreateFoundationRequest;
				requests.push({ organization: String(params.organization), body });
				return HttpResponse.json(
					{ ...MockFoundationNeverApplied, name: body.name },
					{ status: 201 },
				);
			},
		),
	);
	return requests;
};

const renderPage = () =>
	renderWithAuth(<CreateFoundationPage />, {
		route: "/foundations/new",
		path: "/foundations/new",
		extraRoutes: [
			{ path: "/foundations/:organization/:foundation", element: null },
		],
	});

const findDestroyProtectionSwitch = () =>
	screen.findByRole("switch", { name: /prevent destroy/i });

describe("CreateFoundationPage", () => {
	it("creates the foundation in the selected organization and opens it", async () => {
		mockAuthorizationChecks(() => true);
		const requests = captureCreateRequests();
		const user = userEvent.setup();
		const { router } = renderPage();

		const destroyProtection = await findDestroyProtectionSwitch();
		// The switch stays disabled until the apply permission loads.
		await waitFor(() => expect(destroyProtection).toBeEnabled());
		await user.type(
			screen.getByRole("textbox", { name: /^name/i }),
			"build-cache",
		);
		await user.type(
			screen.getByRole("textbox", { name: /display name/i }),
			"Build Cache",
		);
		await user.click(destroyProtection);
		await user.upload(
			screen.getByTestId("file-upload"),
			new File(["terraform"], "foundation.tar", { type: "application/x-tar" }),
		);
		const createButton = screen.getByRole("button", {
			name: "Create foundation",
		});
		// The button is disabled while the archive uploads.
		await waitFor(() => expect(createButton).toBeEnabled());
		await user.click(createButton);

		await waitFor(() => expect(requests).toHaveLength(1));
		expect(requests[0]).toEqual({
			organization: MockDefaultOrganization.name,
			body: {
				name: "build-cache",
				display_name: "Build Cache",
				description: "",
				icon: "",
				provisioner_tags: {},
				prevent_destroy_with_workspaces: false,
				file_id: "some-file-hash",
			},
		});
		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/foundations/${MockDefaultOrganization.name}/build-cache`,
			),
		);
	});

	it("keeps destroy protection on without apply permission", async () => {
		mockAuthorizationChecks((check) => check.action !== "apply");
		const requests = captureCreateRequests();
		const user = userEvent.setup();
		renderPage();

		const destroyProtection = await findDestroyProtectionSwitch();
		// The switch locks once the apply permission check comes back denied.
		await waitFor(() =>
			expect(destroyProtection).toHaveAttribute("aria-disabled", "true"),
		);
		await user.type(
			screen.getByRole("textbox", { name: /^name/i }),
			"build-cache",
		);
		await user.click(destroyProtection);
		await user.click(screen.getByRole("button", { name: "Create foundation" }));

		await waitFor(() => expect(requests).toHaveLength(1));
		expect(requests[0].body.prevent_destroy_with_workspaces).toBe(true);
	});
});
