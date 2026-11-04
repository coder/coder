import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { saveAs } from "file-saver";
import { HttpResponse, http } from "msw";
import * as apiModule from "#/api/api";
import type { Foundation, FoundationBuild } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { linkToFoundationBuild } from "#/modules/navigation";
import { mockAuthorizationChecks } from "#/testHelpers/authorization";
import {
	MockDefaultOrganization,
	MockFoundation,
	MockFoundationApplying,
	MockFoundationBuild,
	MockFoundationBuildLogs,
	MockFoundationDeleteBuild,
	MockFoundationPlanBuild,
	MockFoundationRunningApplyBuild,
} from "#/testHelpers/entities";
import { captureFoundationBuildRequests } from "#/testHelpers/foundations";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { createMockWebSocket } from "#/testHelpers/websockets";
import { FoundationLayout } from "../FoundationLayout";
import FoundationBuildPage from "./FoundationBuildPage";

vi.mock("file-saver", () => ({ saveAs: vi.fn() }));

type WatchOptions = Parameters<typeof apiModule.watchFoundationBuildLogs>[2];

/**
 * Replaces the log stream with one that sends the fixture logs and then calls
 * `afterLogs`, for example to end the stream.
 */
const mockLogStream = (afterLogs?: (options: WatchOptions) => void) =>
	vi
		.spyOn(apiModule, "watchFoundationBuildLogs")
		.mockImplementation((_foundationId, _buildId, options) => {
			for (const log of MockFoundationBuildLogs) {
				options.onMessage(log);
			}
			afterLogs?.(options);
			const [socket] = createMockWebSocket("ws://localhost/logs");
			return socket;
		});

const renderBuildPage = (
	build: FoundationBuild,
	foundation: Foundation = MockFoundation,
) => {
	server.use(
		http.get("/api/experimental/organizations/:organization/foundations", () =>
			HttpResponse.json([foundation]),
		),
		http.get("/api/experimental/foundations/:foundationId", () =>
			HttpResponse.json(foundation),
		),
		http.get("/api/experimental/foundations/:foundationId/builds", () =>
			HttpResponse.json([build]),
		),
		http.get(
			"/api/experimental/foundations/:foundationId/builds/:buildId",
			() => HttpResponse.json(build),
		),
	);
	return renderWithAuth(<FoundationLayout />, {
		route: linkToFoundationBuild(
			MockDefaultOrganization.name,
			foundation.name,
			build.build_number,
		),
		path: "/foundations/:organization/:foundation",
		children: [
			{ path: "builds/:buildNumber", element: <FoundationBuildPage /> },
		],
		extraRoutes: [{ path: "/foundations", element: null }],
	});
};

describe("FoundationBuildPage", () => {
	beforeEach(() => {
		mockAuthorizationChecks(() => true);
	});

	it("cancels a running build", async () => {
		mockLogStream();
		const canceledBuildIds: string[] = [];
		server.use(
			http.patch(
				"/api/experimental/foundations/:foundationId/builds/:buildId/cancel",
				({ params }) => {
					canceledBuildIds.push(String(params.buildId));
					return HttpResponse.json({ message: "Canceling." });
				},
			),
		);
		const user = userEvent.setup();
		renderBuildPage(MockFoundationRunningApplyBuild, MockFoundationApplying);

		await user.click(
			await screen.findByRole("button", { name: "Cancel build" }),
		);

		await waitFor(() =>
			expect(canceledBuildIds).toEqual([MockFoundationRunningApplyBuild.id]),
		);
	});

	it("downloads the state after warning that it holds secrets", async () => {
		mockLogStream();
		server.use(
			http.get(
				"/api/experimental/foundations/:foundationId/builds/:buildId/state",
				() => HttpResponse.json({ version: 4, resources: [] }),
			),
		);
		const user = userEvent.setup();
		renderBuildPage(MockFoundationBuild);

		await user.click(
			await screen.findByRole("button", { name: "Download state…" }),
		);
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Download" }));

		await waitFor(() =>
			expect(saveAs).toHaveBeenCalledWith(
				expect.anything(),
				`${MockFoundation.name}-build-${MockFoundationBuild.build_number}.tfstate.json`,
			),
		);
	});

	it("applies a Plan as the reviewed Plan", async () => {
		mockLogStream();
		const requests = captureFoundationBuildRequests(
			MockFoundationRunningApplyBuild,
		);
		const user = userEvent.setup();
		renderBuildPage(MockFoundationPlanBuild);

		await user.click(
			await screen.findByRole("button", { name: "Apply this Plan…" }),
		);
		const dialog = await screen.findByRole("dialog");
		await user.click(
			await within(dialog).findByRole("button", { name: "Apply" }),
		);

		await waitFor(() => expect(requests).toHaveLength(1));
		expect(requests[0]).toEqual({
			action: "apply",
			version_id: MockFoundationPlanBuild.foundation_version_id,
			plan_build_id: MockFoundationPlanBuild.id,
		});
	});

	it("opens the foundation list once the Destroy that deletes it succeeds", async () => {
		const toastSuccess = vi.spyOn(toast, "success");
		mockLogStream((options) => {
			// The finished stream refetches both, and the list no longer has it.
			server.use(
				http.get(
					"/api/experimental/organizations/:organization/foundations",
					() => HttpResponse.json([]),
				),
				http.get("/api/experimental/foundations/:foundationId", () =>
					HttpResponse.json({ message: "Not found." }, { status: 404 }),
				),
			);
			options.onDone?.();
		});
		const { router } = renderBuildPage(MockFoundationDeleteBuild, {
			...MockFoundation,
			active_build_id: MockFoundationDeleteBuild.id,
		});

		await waitFor(() =>
			expect(router.state.location.pathname).toBe("/foundations"),
		);
		expect(toastSuccess).toHaveBeenCalledWith(
			`Foundation "${MockFoundation.name}" was deleted.`,
		);
	});
});
