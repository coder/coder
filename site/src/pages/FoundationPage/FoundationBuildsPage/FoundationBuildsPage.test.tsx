import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import FoundationLayout from "#/pages/FoundationPage/FoundationLayout";
import { MockOrganization } from "#/testHelpers/entities";
import {
	foundationRoutePath,
	MockFoundation,
	MockFoundationBuildsFirstPage,
} from "#/testHelpers/foundations";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import FoundationBuildsPage from "./FoundationBuildsPage";

describe("FoundationBuildsPage", () => {
	it("requests the next page of builds with Load more", async () => {
		const pages: { limit: string | null; offset: string | null }[] = [];
		server.use(
			http.get(foundationRoutePath, () => HttpResponse.json(MockFoundation)),
			http.get(`${foundationRoutePath}/builds`, ({ request }) => {
				const url = new URL(request.url);
				const offset = url.searchParams.get("offset");
				pages.push({ limit: url.searchParams.get("limit"), offset });
				return HttpResponse.json(
					offset === "0" ? MockFoundationBuildsFirstPage : [],
				);
			}),
		);
		const user = userEvent.setup();

		renderWithAuth(<FoundationLayout />, {
			route: `/foundations/${MockOrganization.name}/${MockFoundation.name}/builds`,
			path: "/foundations/:organization/:foundation",
			children: [{ path: "builds", element: <FoundationBuildsPage /> }],
		});

		await user.click(await screen.findByRole("button", { name: "Load more" }));

		await waitFor(() =>
			expect(pages).toEqual([
				{ limit: "25", offset: "0" },
				{ limit: "25", offset: "25" },
			]),
		);
	});
});
