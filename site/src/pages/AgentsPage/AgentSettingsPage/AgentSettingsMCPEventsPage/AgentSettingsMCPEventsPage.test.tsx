import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type * as DashboardModule from "#/modules/dashboard/useDashboard";
import {
	MockOrganization,
	MockUserMember,
	mockApiError,
} from "#/testHelpers/entities";
import { MockOrganizationMCPEventPreferences } from "#/testHelpers/mcpEvents";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import AgentSettingsMCPEventsPage from "./AgentSettingsMCPEventsPage";

vi.mock("#/hooks/useAuthenticated", () => ({
	useAuthenticated: () => ({
		user: { ...MockUserMember, organization_ids: [MockOrganization.id] },
	}),
}));
vi.mock("#/modules/dashboard/useDashboard", async (importOriginal) => ({
	...(await importOriginal<typeof DashboardModule>()),
	useDashboard: () => ({
		experiments: ["mcp-server-producer-events"],
		organizations: [MockOrganization],
	}),
}));

it("turns an event type on for the member's own resources", async () => {
	const user = userEvent.setup();
	vi.spyOn(
		API.experimental,
		"getOrganizationMCPEventPreferences",
	).mockResolvedValue(MockOrganizationMCPEventPreferences);
	const updatePreferences = vi
		.spyOn(API.experimental, "updateOrganizationMCPEventPreferences")
		.mockResolvedValue(MockOrganizationMCPEventPreferences);
	const router = createMemoryRouter(
		[
			{
				path: "/agents/settings/mcp-events",
				element: <AgentSettingsMCPEventsPage />,
			},
		],
		{ initialEntries: ["/agents/settings/mcp-events"] },
	);
	renderWithRouter(router);

	await user.click(
		await screen.findByRole("switch", { name: "chat.status_changed" }),
	);
	await waitFor(() =>
		expect(updatePreferences).toHaveBeenCalledWith(MockOrganization.id, {
			event_types: { "chat.status_changed": true },
		}),
	);
});

it("reloads the member's choices when a change fails", async () => {
	const user = userEvent.setup();
	const getPreferences = vi
		.spyOn(API.experimental, "getOrganizationMCPEventPreferences")
		.mockResolvedValue(MockOrganizationMCPEventPreferences);
	vi.spyOn(
		API.experimental,
		"updateOrganizationMCPEventPreferences",
	).mockRejectedValue(
		mockApiError({
			message: "This organization does not record chat.status_changed events.",
		}),
	);
	const router = createMemoryRouter(
		[
			{
				path: "/agents/settings/mcp-events",
				element: <AgentSettingsMCPEventsPage />,
			},
		],
		{ initialEntries: ["/agents/settings/mcp-events"] },
	);
	renderWithRouter(router);

	await user.click(
		await screen.findByRole("switch", { name: "chat.status_changed" }),
	);
	await waitFor(() => expect(getPreferences).toHaveBeenCalledTimes(2));
});
