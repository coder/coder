import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type { Permissions } from "#/modules/permissions";
import {
	MockDefaultOrganization,
	MockNoPermissions,
	MockOrganization2,
	MockUserMember,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import InstructionsPage from "./InstructionsPage";

const mockPermissions = vi.hoisted((): { current: Partial<Permissions> } => ({
	current: {},
}));

vi.mock("#/hooks/useAuthenticated", () => ({
	useAuthenticated: () => ({
		user: MockUserMember,
		permissions: { ...MockNoPermissions, ...mockPermissions.current },
	}),
}));
vi.mock("#/modules/dashboard/useDashboard", () => ({
	useDashboard: () => ({
		organizations: [MockDefaultOrganization, MockOrganization2],
	}),
}));

afterEach(() => {
	mockPermissions.current = {};
	vi.restoreAllMocks();
});

const mockInstructionsApi = ({
	canEdit = true,
	readableOrganizations = [MockDefaultOrganization, MockOrganization2],
} = {}) => {
	vi.spyOn(API, "checkAuthorization").mockResolvedValue(
		Object.fromEntries(
			readableOrganizations.flatMap((organization) => [
				[`${organization.id}.viewChatModelConfigs`, true],
				[`${organization.id}.editChatModelConfigs`, canEdit],
			]),
		),
	);
	vi.spyOn(
		API.experimental,
		"getOrganizationChatSystemPrompt",
	).mockImplementation(async (organizationId) => ({
		system_prompt:
			organizationId === MockOrganization2.id
				? "Second organization guidance."
				: "Default organization guidance.",
	}));
	return vi
		.spyOn(API.experimental, "updateOrganizationChatSystemPrompt")
		.mockResolvedValue();
};

const renderPage = () =>
	renderWithRouter(
		createMemoryRouter(
			[{ path: "/ai/settings/instructions", element: <InstructionsPage /> }],
			{ initialEntries: ["/ai/settings/instructions"] },
		),
	);

it("saves edits to the organization picked in the picker", async () => {
	const updateSystemPrompt = mockInstructionsApi();
	const user = userEvent.setup();
	renderPage();

	await user.type(
		await screen.findByRole("textbox", { name: "Organization instructions" }),
		" Unsaved.",
	);
	await user.click(
		screen.getByRole("combobox", {
			name: `Organization ${MockDefaultOrganization.display_name}`,
		}),
	);
	await user.click(
		await screen.findByRole("option", { name: /My Organization 2/ }),
	);
	await waitFor(() =>
		expect(
			screen.getByRole("textbox", { name: "Organization instructions" }),
		).toHaveValue("Second organization guidance."),
	);
	await user.type(
		screen.getByRole("textbox", { name: "Organization instructions" }),
		" Edited.",
	);
	await user.click(screen.getByRole("button", { name: "Save" }));

	await waitFor(() =>
		expect(updateSystemPrompt).toHaveBeenCalledWith(MockOrganization2.id, {
			system_prompt: "Second organization guidance. Edited.",
		}),
	);
});

it("opens an organization whose instructions the user can read", async () => {
	mockInstructionsApi({ readableOrganizations: [MockOrganization2] });
	renderPage();

	await waitFor(() =>
		expect(
			API.experimental.getOrganizationChatSystemPrompt,
		).toHaveBeenCalledWith(MockOrganization2.id),
	);
	expect(
		API.experimental.getOrganizationChatSystemPrompt,
	).not.toHaveBeenCalledWith(MockDefaultOrganization.id);
});

it("keeps the instructions read-only for viewers", async () => {
	mockInstructionsApi({ canEdit: false });
	const user = userEvent.setup();
	renderPage();

	const field = await screen.findByRole("textbox", {
		name: "Organization instructions",
	});
	await user.type(field, " Edited.");

	expect(field).toHaveValue("Default organization guidance.");
});

it("shows viewers the current deployment instructions read-only", async () => {
	mockPermissions.current = { viewDeploymentConfig: true };
	mockInstructionsApi({ readableOrganizations: [] });
	const mockSystemPrompt = {
		system_prompt: "Deployment guidance.",
		include_default_system_prompt: true,
		default_system_prompt: "You are Coder.",
	};
	const getSystemPrompt = vi
		.spyOn(API.experimental, "getChatSystemPrompt")
		.mockResolvedValue(mockSystemPrompt);
	vi.spyOn(API.experimental, "getChatPlanModeInstructions").mockResolvedValue({
		plan_mode_instructions: "",
	});
	const user = userEvent.setup();
	const { queryClient } = renderPage();

	const field = await screen.findByRole("textbox", {
		name: "Additional system instructions",
	});
	await user.type(field, " Edited.");
	expect(field).toHaveValue("Deployment guidance.");

	getSystemPrompt.mockResolvedValue({
		...mockSystemPrompt,
		system_prompt: "Updated deployment guidance.",
	});
	await act(() => queryClient.invalidateQueries());
	await waitFor(() =>
		expect(field).toHaveValue("Updated deployment guidance."),
	);
});

it("keeps an unsaved edit when background refetches fail", async () => {
	const updateSystemPrompt = mockInstructionsApi();
	const user = userEvent.setup();
	const { queryClient } = renderPage();

	await user.type(
		await screen.findByRole("textbox", { name: "Organization instructions" }),
		" Edited.",
	);
	vi.mocked(API.experimental.getOrganizationChatSystemPrompt).mockRejectedValue(
		new Error("prompt unavailable"),
	);
	vi.mocked(API.checkAuthorization).mockRejectedValue(
		new Error("permissions unavailable"),
	);
	await act(() => queryClient.invalidateQueries());
	await screen.findByText("prompt unavailable");
	await screen.findByText("permissions unavailable");

	await user.click(screen.getByRole("button", { name: "Save" }));
	await waitFor(() =>
		expect(updateSystemPrompt).toHaveBeenCalledWith(
			MockDefaultOrganization.id,
			{ system_prompt: "Default organization guidance. Edited." },
		),
	);
});
