import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { API } from "#/api/api";
import { MockDefaultOrganization } from "#/testHelpers/entities";
import { MockFoundation } from "#/testHelpers/foundations";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import CreateFoundationPage from "./CreateFoundationPage";

const renderPage = () =>
	renderWithAuth(<CreateFoundationPage />, {
		route: "/foundations/new",
		path: "/foundations/new",
		extraRoutes: [
			{
				path: "/foundations/:organization/:foundation",
				element: <div>Overview</div>,
			},
		],
	});

describe("CreateFoundationPage", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("sends only the fields that are set and goes to the Overview", async () => {
		const user = userEvent.setup();
		const createFoundation = vi
			.spyOn(API.experimental, "createFoundation")
			.mockResolvedValue({ ...MockFoundation, name: "network" });
		const { router } = renderPage();

		await user.type(await screen.findByLabelText(/^name/i), "network");
		await user.type(screen.getByLabelText(/description/i), "Egress policy");
		await user.click(screen.getByRole("button", { name: "Create foundation" }));

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/foundations/${MockDefaultOrganization.name}/network`,
			),
		);
		expect(createFoundation).toHaveBeenCalledWith(
			MockDefaultOrganization.name,
			{
				name: "network",
				description: "Egress policy",
			},
		);
	});

	it("refuses a scope tag in the tags field", async () => {
		const user = userEvent.setup();
		const createFoundation = vi
			.spyOn(API.experimental, "createFoundation")
			.mockResolvedValue({ ...MockFoundation, name: "network" });
		renderPage();

		await user.type(await screen.findByLabelText(/^name/i), "network");
		await user.type(screen.getByLabelText("Tag key"), "scope");
		await user.type(screen.getByLabelText("Tag value"), "organization");
		await user.click(screen.getByRole("button", { name: "Add tag" }));
		await user.click(screen.getByRole("button", { name: "Create foundation" }));

		await waitFor(() =>
			expect(createFoundation).toHaveBeenCalledWith(
				MockDefaultOrganization.name,
				{ name: "network" },
			),
		);
	});
});
