import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { MockOrganization } from "#/testHelpers/entities";
import { MockOrganizationMCPEventSettings } from "#/testHelpers/mcpEvents";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import MCPEventsPage from "./MCPEventsPage";

vi.mock("#/modules/dashboard/useDashboard", () => ({
	useDashboard: () => ({
		experiments: ["mcp-server-producer-events"],
		organizations: [MockOrganization],
	}),
}));

it("saves every recorded event type when an admin turns one on", async () => {
	const user = userEvent.setup();
	vi.spyOn(API, "checkAuthorization").mockImplementation(async ({ checks }) =>
		Object.fromEntries(Object.keys(checks).map((key) => [key, true])),
	);
	vi.spyOn(
		API.experimental,
		"getOrganizationMCPEventSettings",
	).mockResolvedValue(MockOrganizationMCPEventSettings);
	const updateSettings = vi
		.spyOn(API.experimental, "updateOrganizationMCPEventSettings")
		.mockResolvedValue(MockOrganizationMCPEventSettings);
	const router = createMemoryRouter(
		[{ path: "/ai/settings/mcp-events", element: <MCPEventsPage /> }],
		{ initialEntries: ["/ai/settings/mcp-events"] },
	);
	renderWithRouter(router);

	await user.click(
		await screen.findByRole("switch", { name: "workspace.build.completed" }),
	);
	await waitFor(() =>
		expect(updateSettings).toHaveBeenCalledWith(MockOrganization.id, {
			enabled_event_types: ["workspace.build.completed", "chat.status_changed"],
		}),
	);
});
