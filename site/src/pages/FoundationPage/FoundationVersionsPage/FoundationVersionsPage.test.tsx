import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { API } from "#/api/api";
import { MockOrganization } from "#/testHelpers/entities";
import {
	foundationRoutePath,
	MockFoundation,
	MockFoundationApplyBuild,
	MockFoundationFirstVersion,
	MockFoundationVersionsFirstPage,
} from "#/testHelpers/foundations";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import FoundationLayout from "../FoundationLayout";
import FoundationVersionsPage from "./FoundationVersionsPage";

const organization = MockOrganization.name;
const name = MockFoundation.name;

describe("FoundationVersionsPage", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("requests the next page with Load more", async () => {
		const user = userEvent.setup();
		server.use(
			http.get(foundationRoutePath, () => HttpResponse.json(MockFoundation)),
			http.get(`${foundationRoutePath}/builds/:build`, () =>
				HttpResponse.json(MockFoundationApplyBuild),
			),
		);
		const getFoundationVersions = vi
			.spyOn(API.experimental, "getFoundationVersions")
			.mockImplementation(async (_organization, _foundation, { offset }) =>
				offset === 0
					? MockFoundationVersionsFirstPage
					: [MockFoundationFirstVersion],
			);
		renderWithAuth(<FoundationLayout />, {
			route: `/foundations/${organization}/${name}/versions`,
			path: "/foundations/:organization/:foundation",
			children: [{ path: "versions", element: <FoundationVersionsPage /> }],
		});

		await user.click(await screen.findByRole("button", { name: "Load more" }));

		await waitFor(() =>
			expect(getFoundationVersions).toHaveBeenLastCalledWith(
				organization,
				name,
				{ limit: 25, offset: 25 },
			),
		);
	});
});
