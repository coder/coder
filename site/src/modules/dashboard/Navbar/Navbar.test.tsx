import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { AISettingsIndexRedirect } from "#/pages/AISettingsPage/AISettingsIndexRedirect";
import {
	MockEntitlementsWithAIBridge,
	MockNoPermissions,
	MockUserMember,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { Navbar } from "./Navbar";

describe("Navbar AI settings redirect", () => {
	it.each([
		{ permission: "updateAnyTemplate", expectedPath: "/ai/settings/templates" },
		{
			permission: "updateAnyMCPServerConfig",
			expectedPath: "/ai/settings/mcp-servers",
		},
		{
			permission: "deleteAnyMCPServerConfig",
			expectedPath: "/ai/settings/mcp-servers",
		},
		{
			permission: "createAnyMCPServerConfig",
			expectedPath: "/ai/settings/mcp-servers/add",
		},
	])(
		"routes a member with only $permission from Admin settings to $expectedPath",
		async ({ permission, expectedPath }) => {
			server.use(
				http.get("/api/v2/users/me", () => HttpResponse.json(MockUserMember)),
				http.post("/api/v2/authcheck", () =>
					HttpResponse.json({ ...MockNoPermissions, [permission]: true }),
				),
				http.get("/api/v2/notifications/inbox", () =>
					HttpResponse.json({ notifications: [], unread_count: 0 }),
				),
				http.get(
					"/api/v2/organizations/:organization/chats/models",
					() => new HttpResponse(null, { status: 403 }),
				),
			);
			const user = userEvent.setup();
			const { router } = renderWithAuth(<Navbar />, {
				extraRoutes: [
					{ path: "/ai/settings", element: <AISettingsIndexRedirect /> },
					{ path: expectedPath, element: null },
				],
			});

			await user.click(
				await screen.findByRole("button", { name: "Admin settings" }),
			);
			await user.click(screen.getByRole("menuitem", { name: "AI" }));
			await waitFor(() =>
				expect(router.state.location.pathname).toBe(expectedPath),
			);
		},
	);

	it("routes a member who can only read AI Governance models to the models page", async () => {
		server.use(
			http.get("/api/v2/users/me", () => HttpResponse.json(MockUserMember)),
			http.get("/api/v2/entitlements", () =>
				HttpResponse.json(MockEntitlementsWithAIBridge),
			),
			// Organization checks carry an "<organization ID>." prefix.
			http.post("/api/v2/authcheck", async ({ request }) => {
				const { checks } = (await request.json()) as {
					checks: Record<string, unknown>;
				};
				return HttpResponse.json(
					Object.fromEntries(
						Object.keys(checks).map((key) => [
							key,
							key.endsWith(".viewAIModelConfigs"),
						]),
					),
				);
			}),
			http.get("/api/v2/notifications/inbox", () =>
				HttpResponse.json({ notifications: [], unread_count: 0 }),
			),
			http.get("/api/v2/organizations/:organization/chats/models", () =>
				HttpResponse.json({
					models: [],
					providers: [],
					unsupported_providers: [],
				}),
			),
		);
		const user = userEvent.setup();
		const { router } = renderWithAuth(<Navbar />, {
			extraRoutes: [
				{ path: "/ai/settings", element: <AISettingsIndexRedirect /> },
				{ path: "/ai/settings/models", element: null },
			],
		});

		await user.click(
			await screen.findByRole("button", { name: "Admin settings" }),
		);
		await user.click(await screen.findByRole("menuitem", { name: "AI" }));
		await waitFor(() =>
			expect(router.state.location.pathname).toBe("/ai/settings/models"),
		);
	});
});
