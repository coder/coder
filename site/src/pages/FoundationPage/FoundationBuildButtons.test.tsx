import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { API } from "#/api/api";
import type { Foundation, FoundationImpact } from "#/api/typesGenerated";
import { linkToFoundation, linkToFoundationBuild } from "#/modules/navigation";
import { mockAuthorizationChecks } from "#/testHelpers/authorization";
import {
	MockDefaultOrganization,
	MockFoundation,
	MockFoundationApplying,
	MockFoundationDestroyImpact,
	MockFoundationImpact,
	MockFoundationNeedsReconciliation,
	MockFoundationPlanBuild,
	MockFoundationRunningApplyBuild,
	MockFoundationUnplannedImpact,
	MockFoundationVersion,
} from "#/testHelpers/entities";
import { captureFoundationBuildRequests } from "#/testHelpers/foundations";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { FoundationLayout } from "./FoundationLayout";

const foundationPath = (foundation: Foundation) =>
	linkToFoundation(MockDefaultOrganization.name, foundation.name);

const renderFoundationPage = (foundation: Foundation = MockFoundation) => {
	server.use(
		http.get("/api/experimental/organizations/:organization/foundations", () =>
			HttpResponse.json([foundation]),
		),
		http.get("/api/experimental/foundations/:foundationId", () =>
			HttpResponse.json(foundation),
		),
	);
	return renderWithAuth(<FoundationLayout />, {
		route: foundationPath(foundation),
		path: "/foundations/:organization/:foundation",
		children: [
			{ index: true, element: null },
			{ path: "builds/:buildNumber", element: null },
			{ path: "settings", element: null },
		],
	});
};

const mockImpact = (impact: FoundationImpact) => {
	server.use(
		http.get("/api/experimental/foundations/:foundationId/impact", () =>
			HttpResponse.json(impact),
		),
	);
};

const openDialog = async (
	user: ReturnType<typeof userEvent.setup>,
	name: "Apply…" | "Destroy…",
) => {
	await user.click(await screen.findByRole("button", { name }));
	return screen.findByRole("dialog");
};

describe("FoundationBuildButtons", () => {
	beforeEach(() => {
		mockAuthorizationChecks(() => true);
	});

	it("starts a Plan of the latest version and opens its build", async () => {
		const requests = captureFoundationBuildRequests(MockFoundationPlanBuild);
		const user = userEvent.setup();
		const { router } = renderFoundationPage();

		await user.click(await screen.findByRole("button", { name: "Plan" }));

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				linkToFoundationBuild(
					MockDefaultOrganization.name,
					MockFoundation.name,
					MockFoundationPlanBuild.build_number,
				),
			),
		);
		expect(requests).toEqual([{ action: "plan" }]);
	});

	it.each<[string, Foundation, string, string]>([
		[
			"needs reconciliation",
			MockFoundationNeedsReconciliation,
			"Reconcile the foundation before you apply it.",
			"Reconcile the foundation before you destroy it.",
		],
		[
			"has another Apply running",
			MockFoundationApplying,
			"Another Apply or Destroy is in progress. You can apply once it finishes.",
			"Another Apply or Destroy is in progress. You can destroy once it finishes.",
		],
	])(
		"blocks Apply and Destroy while the foundation %s",
		async (_, foundation, applyReason, destroyReason) => {
			const getImpact = vi.spyOn(API.experimental, "getFoundationImpact");
			const user = userEvent.setup();
			renderFoundationPage(foundation);

			const applyButton = await screen.findByRole("button", { name: "Apply…" });
			const destroyButton = screen.getByRole("button", { name: "Destroy…" });
			await user.click(applyButton);
			await user.click(destroyButton);

			expect(getImpact).not.toHaveBeenCalled();
			expect(applyButton).toHaveAccessibleDescription(applyReason);
			expect(destroyButton).toHaveAccessibleDescription(destroyReason);
		},
	);

	it("applies the Plan that the impact matched to the version", async () => {
		const requests = captureFoundationBuildRequests(
			MockFoundationRunningApplyBuild,
		);
		const user = userEvent.setup();
		const { router } = renderFoundationPage();

		const dialog = await openDialog(user, "Apply…");
		await user.click(
			await within(dialog).findByRole("button", { name: "Apply" }),
		);

		await waitFor(() => expect(requests).toHaveLength(1));
		expect(requests[0]).toEqual({
			action: "apply",
			version_id: MockFoundationVersion.id,
			plan_build_id: MockFoundationImpact.plan_build_id,
		});
		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				linkToFoundationBuild(
					MockDefaultOrganization.name,
					MockFoundation.name,
					MockFoundationRunningApplyBuild.build_number,
				),
			),
		);
	});

	describe("without a Plan of the version", () => {
		it("does not allow destructive changes unless asked to", async () => {
			mockImpact(MockFoundationUnplannedImpact);
			const requests = captureFoundationBuildRequests(
				MockFoundationRunningApplyBuild,
			);
			const user = userEvent.setup();
			renderFoundationPage();

			const dialog = await openDialog(user, "Apply…");
			await user.click(
				await within(dialog).findByRole("button", { name: "Apply" }),
			);

			await waitFor(() => expect(requests).toHaveLength(1));
			expect(requests[0]).toEqual({
				action: "apply",
				version_id: MockFoundationVersion.id,
			});
		});

		it("allows destructive changes when the checkbox is checked", async () => {
			mockImpact(MockFoundationUnplannedImpact);
			const requests = captureFoundationBuildRequests(
				MockFoundationRunningApplyBuild,
			);
			const user = userEvent.setup();
			renderFoundationPage();

			const dialog = await openDialog(user, "Apply…");
			await user.click(
				await within(dialog).findByRole("checkbox", {
					name: "Allow deletes and replacements",
				}),
			);
			await user.click(within(dialog).getByRole("button", { name: "Apply" }));

			await waitFor(() => expect(requests).toHaveLength(1));
			expect(requests[0]).toEqual({
				action: "apply",
				version_id: MockFoundationVersion.id,
				allow_destructive: true,
			});
		});
	});

	it("explains a conflict by its status code and refetches the foundation", async () => {
		server.use(
			http.post("/api/experimental/foundations/:foundationId/builds", () =>
				HttpResponse.json(
					{
						message: "The reviewed Plan is stale.",
						detail: "The foundation's state changed after the Plan ran.",
					},
					{ status: 409 },
				),
			),
		);
		const user = userEvent.setup();
		const { router } = renderFoundationPage();

		const dialog = await openDialog(user, "Apply…");
		const confirmButton = await within(dialog).findByRole("button", {
			name: "Apply",
		});
		const getFoundation = vi.spyOn(API.experimental, "getFoundation");
		await user.click(confirmButton);

		await waitFor(() => expect(getFoundation).toHaveBeenCalled());

		await within(dialog).findByRole("heading", {
			name: "The foundation changed since you reviewed it",
		});
		expect(router.state.location.pathname).toBe(foundationPath(MockFoundation));
	});

	it("does not destroy while destroy protection blocks it", async () => {
		mockImpact({ ...MockFoundationDestroyImpact, destroy_blocked: true });
		const requests = captureFoundationBuildRequests(
			MockFoundationRunningApplyBuild,
		);
		const user = userEvent.setup();
		renderFoundationPage();

		const dialog = await openDialog(user, "Destroy…");
		await user.type(
			await within(dialog).findByLabelText("Name of the foundation to destroy"),
			MockFoundation.name,
		);
		await user.click(within(dialog).getByRole("button", { name: "Destroy" }));

		expect(requests).toEqual([]);
	});

	it("destroys once the foundation's name is typed", async () => {
		mockImpact(MockFoundationDestroyImpact);
		const requests = captureFoundationBuildRequests({
			...MockFoundationRunningApplyBuild,
			action: "destroy",
		});
		const user = userEvent.setup();
		renderFoundationPage({
			...MockFoundation,
			prevent_destroy_with_workspaces: false,
		});

		const dialog = await openDialog(user, "Destroy…");
		await user.type(
			await within(dialog).findByLabelText("Name of the foundation to destroy"),
			MockFoundation.name,
		);
		await user.click(within(dialog).getByRole("button", { name: "Destroy" }));

		await waitFor(() => expect(requests).toEqual([{ action: "destroy" }]));
	});
});
