import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type * as DashboardModule from "#/modules/dashboard/useDashboard";
import {
	MockOrganization,
	MockOrganization2,
	MockUserMember,
	mockApiError,
} from "#/testHelpers/entities";
import { MockOrganizationMCPEventPreferences } from "#/testHelpers/mcpEvents";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import AgentSettingsMCPEventsPage from "./AgentSettingsMCPEventsPage";

vi.mock("#/hooks/useAuthenticated", () => ({
	useAuthenticated: () => ({
		user: {
			...MockUserMember,
			organization_ids: [MockOrganization.id, MockOrganization2.id],
		},
	}),
}));
vi.mock("#/modules/dashboard/useDashboard", async (importOriginal) => ({
	...(await importOriginal<typeof DashboardModule>()),
	useDashboard: () => ({
		experiments: ["mcp-server-producer-events"],
		organizations: [MockOrganization, MockOrganization2],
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

it("opens on the organization in the link and keeps the chosen one in it", async () => {
	const user = userEvent.setup();
	const getPreferences = vi
		.spyOn(API.experimental, "getOrganizationMCPEventPreferences")
		.mockResolvedValue(MockOrganizationMCPEventPreferences);
	const router = createMemoryRouter(
		[
			{
				path: "/agents/settings/mcp-events",
				element: <AgentSettingsMCPEventsPage />,
			},
		],
		{
			initialEntries: [
				`/agents/settings/mcp-events?org=${MockOrganization2.name}`,
			],
		},
	);
	renderWithRouter(router);

	await waitFor(() =>
		expect(getPreferences).toHaveBeenCalledWith(MockOrganization2.id),
	);
	expect(getPreferences).not.toHaveBeenCalledWith(MockOrganization.id);

	await user.click(
		screen.getByRole("combobox", {
			name: `Organization ${MockOrganization2.display_name}`,
		}),
	);
	await user.click(
		screen.getByRole("option", {
			name: new RegExp(`${MockOrganization.display_name}$`),
		}),
	);
	await waitFor(() =>
		expect(router.state.location.search).toBe(`?org=${MockOrganization.name}`),
	);
	await waitFor(() =>
		expect(getPreferences).toHaveBeenCalledWith(MockOrganization.id),
	);
});
