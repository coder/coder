import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { describe, expect, it } from "vitest";
import {
	MockDefaultOrganization,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { OrganizationModelsContext } from "../organizationModels";
import { mockAIModel } from "../testFixtures";
import ModelPageView from "./ModelPageView";

const modelPath = `/ai/settings/models/governance/${mockAIModel.id}`;

const renderView = () =>
	renderWithRouter(
		createMemoryRouter(
			[
				{
					path: "/ai/settings/models/governance/:aiModelId",
					element: (
						<OrganizationModelsContext.Provider
							value={{
								organization: MockDefaultOrganization,
								accessibleOrganizations: [MockDefaultOrganization],
								permissions: MockOrganizationPermissions,
								permissionsByOrganization: {
									[MockDefaultOrganization.id]: MockOrganizationPermissions,
								},
								requestedOrganizationDenied: false,
							}}
						>
							<ModelPageView
								state="loaded"
								model={mockAIModel}
								organizationName={MockDefaultOrganization.name}
							/>
						</OrganizationModelsContext.Provider>
					),
				},
				{ path: "/ai/settings/models", element: <div>Models</div> },
			],
			{ initialEntries: [`${modelPath}?search=gpt`] },
		),
	);

describe("ModelPageView", () => {
	it("goes back to the organization's models and keeps the list's filters", async () => {
		const user = userEvent.setup();
		const { router } = renderView();

		await user.click(
			await screen.findByRole("link", { name: "Back to models" }),
		);

		await waitFor(() => {
			expect(router.state.location.pathname).toBe("/ai/settings/models");
		});
		const params = new URLSearchParams(router.state.location.search);
		expect(params.get("org")).toBe(MockDefaultOrganization.name);
		expect(params.get("search")).toBe("gpt");
	});
});
