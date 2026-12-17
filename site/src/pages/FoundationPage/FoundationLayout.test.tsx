import { waitFor } from "@testing-library/react";
import { HttpResponse, http } from "msw";
import type { Foundation, FoundationBuild } from "#/api/typesGenerated";
import {
	MockFoundation,
	MockFoundationRunningApplyBuild,
} from "#/testHelpers/foundations";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import FoundationLayout from "./FoundationLayout";

const foundationPath =
	"/api/experimental/organizations/:organization/foundations/:foundation";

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
			http.get(foundationPath, () => {
				foundationReads++;
				return HttpResponse.json(
					buildReads < 2 ? mockFoundationInProgress : MockFoundation,
				);
			}),
			http.get(
				`${foundationPath}/builds/${MockFoundationRunningApplyBuild.id}`,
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
			http.get(foundationPath, () =>
				HttpResponse.json(mockFoundationInProgress),
			),
			http.get(
				`${foundationPath}/builds/${MockFoundationRunningApplyBuild.id}`,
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
});
