import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import type { Foundation, UpdateFoundationRequest } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { mockAuthorizationChecks } from "#/testHelpers/authorization";
import {
	MockDefaultOrganization,
	MockFoundation,
	MockFoundationDeleteBuild,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { FoundationLayout } from "../FoundationLayout";
import FoundationSettingsPage from "./FoundationSettingsPage";

const settingsPath = `/foundations/${MockDefaultOrganization.name}/${MockFoundation.name}/settings`;

const captureUpdateRequests = () => {
	const requests: UpdateFoundationRequest[] = [];
	server.use(
		http.patch(
			"/api/experimental/foundations/:foundationId",
			async ({ request }) => {
				const body = (await request.json()) as UpdateFoundationRequest;
				requests.push(body);
				return HttpResponse.json({ ...MockFoundation, ...body });
			},
		),
	);
	return requests;
};

const renderSettingsPage = () =>
	renderWithAuth(<FoundationLayout />, {
		route: settingsPath,
		path: "/foundations/:organization/:foundation",
		children: [{ path: "settings", element: <FoundationSettingsPage /> }],
		extraRoutes: [{ path: "/foundations", element: null }],
	});

const deleteFoundation = async (user: ReturnType<typeof userEvent.setup>) => {
	await user.click(
		await screen.findByRole("button", { name: "Delete foundation" }),
	);
	const dialog = await screen.findByRole("dialog");
	await user.type(
		within(dialog).getByLabelText("Name of the foundation to delete"),
		MockFoundation.name,
	);
	await user.click(within(dialog).getByRole("button", { name: "Delete" }));
};

describe("FoundationSettingsPage", () => {
	it("saves the settings with a PATCH", async () => {
		mockAuthorizationChecks(() => true);
		const requests = captureUpdateRequests();
		const user = userEvent.setup();
		renderSettingsPage();

		const displayName = await screen.findByRole("textbox", {
			name: /display name/i,
		});
		await user.clear(displayName);
		await user.type(displayName, "Primary Network");
		await user.click(screen.getByRole("switch", { name: /prevent destroy/i }));
		await user.click(screen.getByRole("button", { name: "Save" }));

		await waitFor(() => expect(requests).toHaveLength(1));
		expect(requests[0]).toEqual({
			name: MockFoundation.name,
			display_name: "Primary Network",
			description: MockFoundation.description,
			icon: MockFoundation.icon,
			provisioner_tags: MockFoundation.provisioner_tags,
			prevent_destroy_with_workspaces: false,
		});
	});

	it("follows a rename to the new settings URL", async () => {
		mockAuthorizationChecks(() => true);
		const mockRenamedFoundation: Foundation = {
			...MockFoundation,
			name: "primary-network",
		};
		server.use(
			http.patch("/api/experimental/foundations/:foundationId", () => {
				server.use(
					http.get(
						"/api/experimental/organizations/:organization/foundations",
						() => HttpResponse.json([mockRenamedFoundation]),
					),
					http.get("/api/experimental/foundations/:foundationId", () =>
						HttpResponse.json(mockRenamedFoundation),
					),
				);
				return HttpResponse.json(mockRenamedFoundation);
			}),
		);
		const user = userEvent.setup();
		const { router } = renderSettingsPage();

		const name = await screen.findByRole("textbox", { name: /^name/i });
		await user.clear(name);
		await user.type(name, mockRenamedFoundation.name);
		await user.click(screen.getByRole("button", { name: "Save" }));

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/foundations/${MockDefaultOrganization.name}/${mockRenamedFoundation.name}/settings`,
			),
		);
	});

	it("does not change destroy protection without apply permission", async () => {
		mockAuthorizationChecks((check) => check.action !== "apply");
		const requests = captureUpdateRequests();
		const user = userEvent.setup();
		renderSettingsPage();

		await user.click(
			await screen.findByRole("switch", { name: /prevent destroy/i }),
		);
		await user.click(screen.getByRole("button", { name: "Save" }));

		await waitFor(() => expect(requests).toHaveLength(1));
		expect(requests[0].prevent_destroy_with_workspaces).toBe(true);
	});

	it("opens the foundation list after a delete that finishes right away", async () => {
		mockAuthorizationChecks(() => true);
		const user = userEvent.setup();
		const { router } = renderSettingsPage();

		await deleteFoundation(user);

		await waitFor(() =>
			expect(router.state.location.pathname).toBe("/foundations"),
		);
	});

	it("stays on the page while the Destroy queued by a delete runs", async () => {
		mockAuthorizationChecks(() => true);
		const toastSuccess = vi.spyOn(toast, "success");
		const mockDeletingFoundation: Foundation = {
			...MockFoundation,
			active_build_id: MockFoundationDeleteBuild.id,
		};
		server.use(
			http.delete("/api/experimental/foundations/:foundationId", () => {
				server.use(
					http.get("/api/experimental/foundations/:foundationId", () =>
						HttpResponse.json(mockDeletingFoundation),
					),
				);
				return HttpResponse.json(MockFoundationDeleteBuild, { status: 202 });
			}),
			http.get(
				"/api/experimental/foundations/:foundationId/builds/:buildId",
				() => HttpResponse.json(MockFoundationDeleteBuild),
			),
		);
		const user = userEvent.setup();
		const { router } = renderSettingsPage();

		await deleteFoundation(user);

		await waitFor(() =>
			expect(toastSuccess).toHaveBeenCalledWith(
				`A Destroy of "${MockFoundation.name}" was queued.`,
				expect.anything(),
			),
		);
		expect(router.state.location.pathname).toBe(settingsPath);
	});
});
