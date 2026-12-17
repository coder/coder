import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import type {
	CreateFoundationPlanRequest,
	Foundation,
	FoundationBuild,
} from "#/api/typesGenerated";
import { MockOrganization } from "#/testHelpers/entities";
import {
	foundationRoutePath,
	MockFoundation,
	MockFoundationPermissions,
	MockFoundationPlanBuild,
	MockFoundationRunningApplyBuild,
} from "#/testHelpers/foundations";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import FoundationLayout from "./FoundationLayout";

const mockFoundationInProgress: Foundation = {
	...MockFoundation,
	in_progress_build_id: MockFoundationRunningApplyBuild.id,
};
const mockSucceededApplyBuild: FoundationBuild = {
	...MockFoundationRunningApplyBuild,
	job: { ...MockFoundationRunningApplyBuild.job, status: "succeeded" },
};

describe("FoundationLayout", () => {
	afterEach(() => {
		vi.useRealTimers();
	});

	it("reads the build in progress on an interval until it finishes", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		let foundationReads = 0;
		let buildReads = 0;
		server.use(
			http.get(foundationRoutePath, () => {
				foundationReads++;
				return HttpResponse.json(
					buildReads < 2 ? mockFoundationInProgress : MockFoundation,
				);
			}),
			http.get(
				`${foundationRoutePath}/builds/${MockFoundationRunningApplyBuild.id}`,
				() => {
					buildReads++;
					return HttpResponse.json(
						buildReads < 2
							? MockFoundationRunningApplyBuild
							: mockSucceededApplyBuild,
					);
				},
			),
		);

		renderWithAuth(<FoundationLayout />, {
			route: `/foundations/my-organization/${MockFoundation.name}`,
			path: "/foundations/:organization/:foundation",
		});

		await waitFor(() => expect(buildReads).toBe(1));
		await vi.advanceTimersByTimeAsync(5_000);
		await waitFor(() => expect(buildReads).toBe(2));
		await waitFor(() => expect(foundationReads).toBe(2));

		await vi.advanceTimersByTimeAsync(15_000);
		expect(buildReads).toBe(2);
	});

	it("keeps reading the build in progress after a failed read, until a read is refused", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		const responses = [
			() => HttpResponse.json(MockFoundationRunningApplyBuild),
			() => HttpResponse.json({ message: "Unavailable." }, { status: 500 }),
			() => HttpResponse.json(MockFoundationRunningApplyBuild),
			() => HttpResponse.json({ message: "Not found." }, { status: 404 }),
		];
		let buildReads = 0;
		server.use(
			http.get(foundationRoutePath, () =>
				HttpResponse.json(mockFoundationInProgress),
			),
			http.get(
				`${foundationRoutePath}/builds/${MockFoundationRunningApplyBuild.id}`,
				() => {
					const respond = responses[Math.min(buildReads, responses.length - 1)];
					buildReads++;
					return respond();
				},
			),
		);

		renderWithAuth(<FoundationLayout />, {
			route: `/foundations/my-organization/${MockFoundation.name}`,
			path: "/foundations/:organization/:foundation",
		});

		await waitFor(() => expect(buildReads).toBe(1));
		for (const reads of [2, 3, 4]) {
			await vi.advanceTimersByTimeAsync(5_000);
			await waitFor(() => expect(buildReads).toBe(reads));
		}

		await vi.advanceTimersByTimeAsync(15_000);
		expect(buildReads).toBe(4);
	});

	it.each<
		[
			string,
			(user: ReturnType<typeof userEvent.setup>) => Promise<void>,
			CreateFoundationPlanRequest,
		]
	>([
		[
			"a plan of the latest version",
			async (user) => {
				await user.click(await screen.findByRole("button", { name: "Plan" }));
			},
			{ plan_mode: "normal" },
		],
		[
			"a destroy plan",
			async (user) => {
				await user.click(
					await screen.findByRole("button", { name: "Open menu" }),
				);
				await user.click(
					await screen.findByRole("menuitem", { name: "Plan a destroy" }),
				);
			},
			{ plan_mode: "destroy" },
		],
	])("starts %s and goes to its page", async (_, start, expected) => {
		const requests: unknown[] = [];
		server.use(
			http.get(foundationRoutePath, () => HttpResponse.json(MockFoundation)),
			http.post("/api/v2/authcheck", () =>
				HttpResponse.json(MockFoundationPermissions),
			),
			http.post(`${foundationRoutePath}/plan`, async ({ request }) => {
				requests.push(await request.json());
				return HttpResponse.json(
					{ ...MockFoundationPlanBuild, build_number: 23 },
					{ status: 201 },
				);
			}),
		);
		const user = userEvent.setup();
		const { router } = renderWithAuth(<FoundationLayout />, {
			route: `/foundations/${MockOrganization.name}/${MockFoundation.name}`,
			path: "/foundations/:organization/:foundation",
			children: [{ path: "builds/:buildNumber", element: <div /> }],
		});

		await start(user);

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/foundations/${MockOrganization.name}/${MockFoundation.name}/builds/23`,
			),
		);
		expect(requests).toEqual([expected]);
	});
});
