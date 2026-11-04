import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http, type PathParams } from "msw";
import { API } from "#/api/api";
import type {
	CreateFoundationVersionRequest,
	FoundationVersion,
} from "#/api/typesGenerated";
import { linkToFoundation, linkToFoundationBuild } from "#/modules/navigation";
import { mockAuthorizationChecks } from "#/testHelpers/authorization";
import {
	MockDefaultOrganization,
	MockFoundation,
	MockFoundationOlderVersion,
	MockFoundationPlanBuild,
	MockFoundationRestoredVersion,
} from "#/testHelpers/entities";
import { captureFoundationBuildRequests } from "#/testHelpers/foundations";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { FoundationLayout } from "../FoundationLayout";
import FoundationVersionsPage from "./FoundationVersionsPage";

const renderVersionsPage = () =>
	renderWithAuth(<FoundationLayout />, {
		route: `${linkToFoundation(MockDefaultOrganization.name, MockFoundation.name)}/versions`,
		path: "/foundations/:organization/:foundation",
		children: [
			{ path: "versions", element: <FoundationVersionsPage /> },
			{ path: "builds/:buildNumber", element: null },
		],
	});

const openVersionMenu = async (
	user: ReturnType<typeof userEvent.setup>,
	version: FoundationVersion,
) => {
	await user.click(
		await screen.findByRole("button", {
			name: `Actions for version ${version.name}`,
		}),
	);
	return screen.findByRole("menu");
};

describe("FoundationVersionsPage", () => {
	beforeEach(() => {
		mockAuthorizationChecks(() => true);
	});

	it("plans a version and opens the Plan", async () => {
		const requests = captureFoundationBuildRequests(MockFoundationPlanBuild);
		const user = userEvent.setup();
		const { router } = renderVersionsPage();

		const menu = await openVersionMenu(user, MockFoundationOlderVersion);
		await user.click(
			within(menu).getByRole("menuitem", { name: "Plan this version" }),
		);

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				linkToFoundationBuild(
					MockDefaultOrganization.name,
					MockFoundation.name,
					MockFoundationPlanBuild.build_number,
				),
			),
		);
		expect(requests).toEqual([
			{ action: "plan", version_id: MockFoundationOlderVersion.id },
		]);
	});

	it("restores a version as a new one and opens the Apply dialog for it", async () => {
		const requests: CreateFoundationVersionRequest[] = [];
		server.use(
			http.post<PathParams, CreateFoundationVersionRequest>(
				"/api/experimental/foundations/:foundationId/versions",
				async ({ request }) => {
					requests.push(await request.json());
					return HttpResponse.json(MockFoundationRestoredVersion, {
						status: 201,
					});
				},
			),
		);
		const getImpact = vi.spyOn(API.experimental, "getFoundationImpact");
		const user = userEvent.setup();
		renderVersionsPage();

		const menu = await openVersionMenu(user, MockFoundationOlderVersion);
		await user.click(within(menu).getByRole("menuitem", { name: /restore/i }));

		await waitFor(() =>
			expect(getImpact).toHaveBeenCalledWith(
				MockFoundation.id,
				"apply",
				MockFoundationRestoredVersion.id,
			),
		);
		expect(requests).toEqual([
			{ from_version_id: MockFoundationOlderVersion.id },
		]);
	});

	it("returns focus to the version's menu when the Apply dialog closes", async () => {
		const user = userEvent.setup();
		renderVersionsPage();

		const menuButton = await screen.findByRole("button", {
			name: `Actions for version ${MockFoundationOlderVersion.name}`,
		});
		await user.click(menuButton);
		await user.click(
			within(await screen.findByRole("menu")).getByRole("menuitem", {
				name: /apply/i,
			}),
		);
		await user.click(
			within(await screen.findByRole("dialog")).getByRole("button", {
				name: "Cancel",
			}),
		);

		await waitFor(() => expect(menuButton).toHaveFocus());
	});
});
