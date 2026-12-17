import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { API } from "#/api/api";
import { MockOrganization } from "#/testHelpers/entities";
import {
	foundationRoutePath,
	MockFoundation,
	MockFoundationApplyBuild,
	MockFoundationFirstVersion,
	MockFoundationPermissions,
	MockFoundationVersion,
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

	it("starts a plan of a version from its row's menu", async () => {
		const requests: unknown[] = [];
		const user = userEvent.setup();
		server.use(
			http.get(foundationRoutePath, () => HttpResponse.json(MockFoundation)),
			http.post("/api/v2/authcheck", () =>
				HttpResponse.json(MockFoundationPermissions),
			),
			http.get(`${foundationRoutePath}/builds/:build`, () =>
				HttpResponse.json(MockFoundationApplyBuild),
			),
			http.get(`${foundationRoutePath}/versions`, () =>
				HttpResponse.json([MockFoundationVersion, MockFoundationFirstVersion]),
			),
			http.post(`${foundationRoutePath}/plan`, async ({ request }) => {
				requests.push(await request.json());
				return HttpResponse.json(
					{ ...MockFoundationApplyBuild, action: "plan", build_number: 23 },
					{ status: 201 },
				);
			}),
		);
		const { router } = renderWithAuth(<FoundationLayout />, {
			route: `/foundations/${organization}/${name}/versions`,
			path: "/foundations/:organization/:foundation",
			children: [
				{ path: "versions", element: <FoundationVersionsPage /> },
				{ path: "builds/:buildNumber", element: <div /> },
			],
		});

		await screen.findByRole("link", { name: MockFoundationFirstVersion.name });
		const rowMenus = within(
			screen.getByRole("table", { name: "Versions" }),
		).getAllByRole("button", { name: "Open menu" });
		await user.click(rowMenus[1]);
		await user.click(await screen.findByRole("menuitem", { name: "Plan" }));

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/foundations/${organization}/${name}/builds/23`,
			),
		);
		expect(requests).toEqual([
			{ plan_mode: "normal", version_id: MockFoundationFirstVersion.id },
		]);
	});
});
