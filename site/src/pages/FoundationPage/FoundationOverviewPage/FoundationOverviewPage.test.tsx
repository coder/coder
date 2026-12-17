import { waitFor } from "@testing-library/react";
import { HttpResponse, http } from "msw";
import FoundationLayout from "#/pages/FoundationPage/FoundationLayout";
import {
	foundationRoutePath,
	MockFoundation,
	MockFoundationApplyBuild,
	MockFoundationPlanBuild,
	MockFoundationRunningApplyBuild,
	MockFoundationVersion,
} from "#/testHelpers/foundations";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import FoundationOverviewPage from "./FoundationOverviewPage";

const renderOverview = () =>
	renderWithAuth(<FoundationLayout />, {
		route: `/foundations/my-organization/${MockFoundation.name}`,
		path: "/foundations/:organization/:foundation",
		children: [{ index: true, element: <FoundationOverviewPage /> }],
	});

describe("FoundationOverviewPage", () => {
	afterEach(() => {
		vi.useRealTimers();
	});

	it("does not read a finished build again while it is shown", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		let appliedBuildReads = 0;
		server.use(
			http.get(foundationRoutePath, () => HttpResponse.json(MockFoundation)),
			http.get(`${foundationRoutePath}/builds`, () =>
				HttpResponse.json([MockFoundationApplyBuild]),
			),
			http.get(
				`${foundationRoutePath}/builds/${MockFoundationApplyBuild.id}`,
				() => {
					appliedBuildReads++;
					return HttpResponse.json(MockFoundationApplyBuild);
				},
			),
			http.get(`${foundationRoutePath}/versions/:version`, () =>
				HttpResponse.json(MockFoundationVersion),
			),
		);

		renderOverview();

		await waitFor(() => expect(appliedBuildReads).toBe(1));
		await vi.advanceTimersByTimeAsync(20_000);
		expect(appliedBuildReads).toBe(1);
	});

	it("reads the builds every 30 seconds and the foundation again when a new apply appears", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		let foundationReads = 0;
		let buildsReads = 0;
		server.use(
			http.get(foundationRoutePath, () => {
				foundationReads++;
				return HttpResponse.json(MockFoundation);
			}),
			http.get(`${foundationRoutePath}/builds`, () => {
				buildsReads++;
				return HttpResponse.json(
					buildsReads < 2
						? [MockFoundationPlanBuild, MockFoundationApplyBuild]
						: [
								MockFoundationRunningApplyBuild,
								MockFoundationPlanBuild,
								MockFoundationApplyBuild,
							],
				);
			}),
			http.get(`${foundationRoutePath}/builds/:build`, ({ params }) =>
				HttpResponse.json(
					params.build === MockFoundationPlanBuild.id
						? MockFoundationPlanBuild
						: MockFoundationApplyBuild,
				),
			),
			http.get(`${foundationRoutePath}/versions/:version`, () =>
				HttpResponse.json(MockFoundationVersion),
			),
		);

		renderOverview();

		await waitFor(() => expect(buildsReads).toBe(1));
		expect(foundationReads).toBe(1);
		await vi.advanceTimersByTimeAsync(30_000);
		await waitFor(() => expect(buildsReads).toBe(2));
		await waitFor(() => expect(foundationReads).toBe(2));
	});
});
