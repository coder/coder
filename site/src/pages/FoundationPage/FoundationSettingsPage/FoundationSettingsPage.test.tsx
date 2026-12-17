import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { API } from "#/api/api";
import { foundationKey } from "#/api/queries/foundations";
import type { AuthorizationRequest, Foundation } from "#/api/typesGenerated";
import { MockOrganization } from "#/testHelpers/entities";
import {
	foundationRoutePath,
	MockFoundation,
	MockUnprotectedFoundation,
} from "#/testHelpers/foundations";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import FoundationLayout from "../FoundationLayout";
import FoundationSettingsPage from "./FoundationSettingsPage";

const organization = MockOrganization.name;

const denyChecks = (denied: readonly string[]) => {
	server.use(
		http.post<never, AuthorizationRequest>(
			"/api/v2/authcheck",
			async ({ request }) => {
				const { checks } = await request.json();
				return HttpResponse.json(
					Object.fromEntries(
						Object.keys(checks).map((key) => [key, !denied.includes(key)]),
					),
				);
			},
		),
	);
};

const renderSettings = (foundation: Foundation = MockFoundation) => {
	server.use(
		http.get(foundationRoutePath, () => HttpResponse.json(foundation)),
	);
	return renderWithAuth(<FoundationLayout />, {
		route: `/foundations/${organization}/${foundation.name}/settings`,
		path: "/foundations/:organization/:foundation",
		children: [{ path: "settings", element: <FoundationSettingsPage /> }],
		extraRoutes: [{ path: "/foundations", element: <div>Foundations</div> }],
	});
};

describe("FoundationSettingsPage", () => {
	beforeEach(() => {
		denyChecks([]);
	});

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("sends only the changed fields", async () => {
		const user = userEvent.setup();
		const updateFoundation = vi
			.spyOn(API.experimental, "updateFoundation")
			.mockResolvedValue(MockFoundation);
		renderSettings();

		const displayName = await screen.findByLabelText("Display name");
		await user.clear(displayName);
		await user.type(displayName, "Platform services");
		await user.click(screen.getByRole("button", { name: "Save" }));

		await waitFor(() =>
			expect(updateFoundation).toHaveBeenCalledWith(
				organization,
				MockFoundation.name,
				{ display_name: "Platform services" },
			),
		);
	});

	it("moves to the new URL after a rename", async () => {
		const user = userEvent.setup();
		vi.spyOn(API.experimental, "updateFoundation").mockResolvedValue({
			...MockFoundation,
			name: "platform",
		});
		const { router } = renderSettings();

		const name = await screen.findByLabelText(/^name/i);
		await user.clear(name);
		await user.type(name, "platform");
		await user.click(screen.getByRole("button", { name: "Save" }));

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/foundations/${organization}/platform/settings`,
			),
		);
	});

	it("sends no destroy protection without the apply permission", async () => {
		denyChecks(["canApplyFoundation"]);
		const user = userEvent.setup();
		const updateFoundation = vi
			.spyOn(API.experimental, "updateFoundation")
			.mockResolvedValue(MockFoundation);
		renderSettings();

		await user.click(
			await screen.findByRole("switch", { name: /destroy protection/i }),
		);
		await user.type(screen.getByLabelText("Description"), " and more");
		await user.click(screen.getByRole("button", { name: "Save" }));

		await waitFor(() =>
			expect(updateFoundation).toHaveBeenCalledWith(
				organization,
				MockFoundation.name,
				{ description: `${MockFoundation.description} and more` },
			),
		);
	});

	it("shows the saved values after a save", async () => {
		const user = userEvent.setup();
		const mockSavedFoundation: Foundation = {
			...MockFoundation,
			display_name: "Platform Services",
		};
		vi.spyOn(API.experimental, "updateFoundation").mockResolvedValue(
			mockSavedFoundation,
		);
		renderSettings();

		const displayName = await screen.findByLabelText("Display name");
		await user.clear(displayName);
		await user.type(displayName, "platform services");
		await user.click(screen.getByRole("button", { name: "Save" }));

		await waitFor(() => expect(displayName).toHaveValue("Platform Services"));
	});

	it("shows a new read of the foundation while there are no edits", async () => {
		const { queryClient } = renderSettings();

		const displayName = await screen.findByLabelText("Display name");
		server.use(
			http.get(foundationRoutePath, () =>
				HttpResponse.json({ ...MockFoundation, display_name: "Renamed" }),
			),
		);
		await queryClient.refetchQueries({
			queryKey: foundationKey(organization, MockFoundation.name),
			exact: true,
		});

		await waitFor(() => expect(displayName).toHaveValue("Renamed"));
	});

	it("keeps an edited value when the foundation is read again", async () => {
		const user = userEvent.setup();
		const updateFoundation = vi
			.spyOn(API.experimental, "updateFoundation")
			.mockResolvedValue(MockFoundation);
		const { queryClient } = renderSettings();

		const description = await screen.findByLabelText("Description");
		await user.clear(description);
		await user.type(description, "Edited");
		server.use(
			http.get(foundationRoutePath, () =>
				HttpResponse.json({ ...MockFoundation, display_name: "Renamed" }),
			),
		);
		await queryClient.refetchQueries({
			queryKey: foundationKey(organization, MockFoundation.name),
			exact: true,
		});
		await screen.findByText("Renamed");
		await user.click(screen.getByRole("button", { name: "Save" }));

		await waitFor(() =>
			expect(updateFoundation).toHaveBeenCalledWith(
				organization,
				MockFoundation.name,
				{ description: "Edited" },
			),
		);
	});

	it.each([
		["Detach the 2 attached templates", { force: true, orphan: false }],
		["Delete and leave the resources in place", { force: false, orphan: true }],
	])(
		"deletes with only %s checked and goes to the list",
		async (checkbox, options) => {
			const user = userEvent.setup();
			const deleteFoundation = vi
				.spyOn(API.experimental, "deleteFoundation")
				.mockResolvedValue();
			const { router } = renderSettings(MockUnprotectedFoundation);

			await user.click(
				await screen.findByRole("button", { name: "Delete this foundation" }),
			);
			await user.type(
				screen.getByLabelText("Name of the foundation to delete"),
				MockFoundation.name,
			);
			await user.click(screen.getByRole("checkbox", { name: checkbox }));
			await user.click(screen.getByRole("button", { name: "Delete" }));

			await waitFor(() =>
				expect(router.state.location.pathname).toBe("/foundations"),
			);
			expect(deleteFoundation).toHaveBeenCalledWith(
				organization,
				MockFoundation.name,
				options,
			);
		},
	);
});
