import { MutationObserver, QueryClient, QueryObserver } from "react-query";
import { afterEach, describe, expect, it, type MockInstance, vi } from "vitest";
import { API } from "#/api/api";
import type { FoundationBuild } from "#/api/typesGenerated";
import {
	MockFoundation,
	MockFoundationBuild,
	MockFoundationFailedBuild,
	MockFoundationImpact,
	MockFoundationNeedsReconciliation,
	MockFoundationNeverApplied,
	MockFoundationOutputSnapshots,
	MockFoundationPlanBuild,
	MockFoundationRunningApplyBuild,
	MockFoundationVersion,
	MockTemplate,
	MockTemplateFoundationSwitchImpact,
} from "#/testHelpers/entities";
import {
	attachTemplateFoundation,
	cancelFoundationBuild,
	createFoundation,
	createFoundationBuild,
	createFoundationVersion,
	deleteFoundation,
	detachTemplateFoundation,
	downloadFoundationBuildState,
	foundation,
	foundationBuild,
	foundationBuilds,
	foundationImpact,
	foundationOutputSnapshots,
	foundations,
	foundationVersion,
	foundationVersions,
	invalidateFinishedFoundationBuild,
	reconcileFoundation,
	templateFoundationSwitchImpact,
	updateFoundation,
} from "./foundations";
import { template, templateByName, templates } from "./templates";

const axiosInstance = API.getAxiosInstance();

const foundationId = MockFoundation.id;
const foundationPath = `/api/experimental/foundations/${foundationId}`;

const mockDeletingDestroyBuild: FoundationBuild = {
	...MockFoundationBuild,
	action: "destroy",
	delete_on_success: true,
};

const keys = {
	list: foundations(MockFoundation.organization_id).queryKey,
	detail: foundation(foundationId).queryKey,
	impact: foundationImpact(foundationId, "apply").queryKey,
	versions: foundationVersions(foundationId).queryKey,
	version: foundationVersion(foundationId, MockFoundationVersion.id).queryKey,
	builds: foundationBuilds(foundationId).queryKey,
	build: foundationBuild(foundationId, MockFoundationBuild.id).queryKey,
	snapshots: foundationOutputSnapshots(foundationId).queryKey,
	switchImpact: templateFoundationSwitchImpact(
		MockTemplate.id,
		MockFoundationNeverApplied.id,
	).queryKey,
};

const createSeededQueryClient = (): QueryClient => {
	const queryClient = new QueryClient({
		defaultOptions: {
			queries: {
				retry: false,
				gcTime: Number.POSITIVE_INFINITY,
				refetchOnWindowFocus: false,
				networkMode: "offlineFirst",
			},
		},
	});
	queryClient.setQueryData(keys.list, [MockFoundation]);
	queryClient.setQueryData(keys.detail, MockFoundation);
	queryClient.setQueryData(keys.impact, MockFoundationImpact);
	queryClient.setQueryData(keys.versions, [MockFoundationVersion]);
	queryClient.setQueryData(keys.version, MockFoundationVersion);
	queryClient.setQueryData(keys.builds, [MockFoundationBuild]);
	queryClient.setQueryData(keys.build, MockFoundationBuild);
	queryClient.setQueryData(keys.snapshots, MockFoundationOutputSnapshots);
	queryClient.setQueryData(
		keys.switchImpact,
		MockTemplateFoundationSwitchImpact,
	);
	return queryClient;
};

const isInvalidated = (
	queryClient: QueryClient,
	queryKey: readonly unknown[],
) => queryClient.getQueryState(queryKey)?.isInvalidated;

const invalidatedKeyNames = (queryClient: QueryClient) =>
	Object.entries(keys)
		.filter(([, queryKey]) => isInvalidated(queryClient, queryKey))
		.map(([name]) => name);

const seedTemplateQueries = (queryClient: QueryClient) => {
	const templateKeys = {
		byId: template(MockTemplate.id).queryKey,
		byName: templateByName(MockTemplate.organization_name, MockTemplate.name)
			.queryKey,
		list: templates().queryKey,
	};
	queryClient.setQueryData(templateKeys.byId, MockTemplate);
	queryClient.setQueryData(templateKeys.byName, MockTemplate);
	queryClient.setQueryData(templateKeys.list, [MockTemplate]);
	return templateKeys;
};

afterEach(() => {
	vi.restoreAllMocks();
});

describe("foundation queries", () => {
	it.each<{
		name: string;
		fetch: (queryClient: QueryClient) => Promise<unknown>;
		path: string;
		data: unknown;
	}>([
		{
			name: "foundations",
			fetch: (queryClient) => queryClient.fetchQuery(foundations("my-org")),
			path: "/api/experimental/organizations/my-org/foundations",
			data: [
				MockFoundation,
				MockFoundationNeverApplied,
				MockFoundationNeedsReconciliation,
			],
		},
		{
			name: "foundation",
			fetch: (queryClient) => queryClient.fetchQuery(foundation(foundationId)),
			path: foundationPath,
			data: MockFoundation,
		},
		{
			name: "foundationVersions",
			fetch: (queryClient) =>
				queryClient.fetchQuery(foundationVersions(foundationId)),
			path: `${foundationPath}/versions`,
			data: [MockFoundationVersion],
		},
		{
			name: "foundationVersion",
			fetch: (queryClient) =>
				queryClient.fetchQuery(
					foundationVersion(foundationId, MockFoundationVersion.id),
				),
			path: `${foundationPath}/versions/${MockFoundationVersion.id}`,
			data: MockFoundationVersion,
		},
		{
			name: "foundationBuilds",
			fetch: (queryClient) =>
				queryClient.fetchQuery(
					foundationBuilds(foundationId, { limit: 25, offset: 50 }),
				),
			path: `${foundationPath}/builds?limit=25&offset=50`,
			data: [
				MockFoundationRunningApplyBuild,
				MockFoundationPlanBuild,
				MockFoundationFailedBuild,
				MockFoundationBuild,
			],
		},
		{
			name: "foundationBuild",
			fetch: (queryClient) =>
				queryClient.fetchQuery(
					foundationBuild(foundationId, MockFoundationPlanBuild.id),
				),
			path: `${foundationPath}/builds/${MockFoundationPlanBuild.id}`,
			data: MockFoundationPlanBuild,
		},
		{
			name: "foundationImpact",
			fetch: (queryClient) =>
				queryClient.fetchQuery(
					foundationImpact(foundationId, "apply", MockFoundationVersion.id),
				),
			path: `${foundationPath}/impact?action=apply&version_id=${MockFoundationVersion.id}`,
			data: MockFoundationImpact,
		},
		{
			name: "foundationOutputSnapshots",
			fetch: (queryClient) =>
				queryClient.fetchQuery(foundationOutputSnapshots(foundationId)),
			path: `${foundationPath}/snapshots`,
			data: MockFoundationOutputSnapshots,
		},
		{
			name: "templateFoundationSwitchImpact",
			fetch: (queryClient) =>
				queryClient.fetchQuery(
					templateFoundationSwitchImpact(
						MockTemplate.id,
						MockFoundationNeverApplied.id,
					),
				),
			path: `/api/experimental/templates/${MockTemplate.id}/foundation/switch-impact?foundation_id=${MockFoundationNeverApplied.id}`,
			data: MockTemplateFoundationSwitchImpact,
		},
	])("$name fetches $path", async ({ fetch, path, data }) => {
		const get = vi.spyOn(axiosInstance, "get").mockResolvedValueOnce({ data });

		await expect(fetch(createSeededQueryClient())).resolves.toEqual(data);
		expect(get).toHaveBeenCalledWith(path);
	});

	it("omits the version from a Destroy impact", async () => {
		const get = vi
			.spyOn(axiosInstance, "get")
			.mockResolvedValueOnce({ data: MockFoundationImpact });

		await createSeededQueryClient().fetchQuery(
			foundationImpact(foundationId, "destroy"),
		);

		expect(get).toHaveBeenCalledWith(`${foundationPath}/impact?action=destroy`);
	});

	it("waits for a target foundation before assessing a switch", () => {
		const get = vi.spyOn(axiosInstance, "get");
		const observer = new QueryObserver(
			createSeededQueryClient(),
			templateFoundationSwitchImpact(MockTemplate.id, undefined),
		);

		const unsubscribe = observer.subscribe(() => {});

		expect(observer.getCurrentResult().fetchStatus).toBe("idle");
		expect(get).not.toHaveBeenCalled();
		unsubscribe();
	});
});

describe("foundation mutations", () => {
	it.each<{
		name: string;
		mockRequest: () => MockInstance;
		run: (queryClient: QueryClient) => Promise<unknown>;
		request: unknown[];
		invalidated: (keyof typeof keys)[];
	}>([
		{
			name: "createFoundation",
			mockRequest: () =>
				vi
					.spyOn(axiosInstance, "post")
					.mockResolvedValueOnce({ data: MockFoundationNeverApplied }),
			run: (queryClient) =>
				new MutationObserver(
					queryClient,
					createFoundation(queryClient, "my-org"),
				).mutate({ name: MockFoundationNeverApplied.name }),
			request: [
				"/api/experimental/organizations/my-org/foundations",
				{ name: MockFoundationNeverApplied.name },
			],
			invalidated: ["list"],
		},
		{
			name: "updateFoundation",
			mockRequest: () =>
				vi
					.spyOn(axiosInstance, "patch")
					.mockResolvedValueOnce({ data: MockFoundation }),
			run: (queryClient) =>
				new MutationObserver(
					queryClient,
					updateFoundation(queryClient, foundationId),
				).mutate({ prevent_destroy_with_workspaces: false }),
			request: [foundationPath, { prevent_destroy_with_workspaces: false }],
			invalidated: ["list", "detail", "impact"],
		},
		{
			name: "createFoundationVersion",
			mockRequest: () =>
				vi
					.spyOn(axiosInstance, "post")
					.mockResolvedValueOnce({ data: MockFoundationVersion }),
			run: (queryClient) =>
				new MutationObserver(
					queryClient,
					createFoundationVersion(queryClient, foundationId),
				).mutate({ file_id: MockFoundationVersion.file_id }),
			request: [
				`${foundationPath}/versions`,
				{ file_id: MockFoundationVersion.file_id },
			],
			invalidated: ["list", "detail", "impact", "versions"],
		},
		{
			name: "createFoundationBuild",
			mockRequest: () =>
				vi
					.spyOn(axiosInstance, "post")
					.mockResolvedValueOnce({ data: MockFoundationRunningApplyBuild }),
			run: (queryClient) =>
				new MutationObserver(
					queryClient,
					createFoundationBuild(queryClient, foundationId),
				).mutate({
					action: "apply",
					plan_build_id: MockFoundationPlanBuild.id,
				}),
			request: [
				`${foundationPath}/builds`,
				{ action: "apply", plan_build_id: MockFoundationPlanBuild.id },
			],
			invalidated: ["list", "detail", "impact", "builds", "build"],
		},
		{
			name: "cancelFoundationBuild",
			mockRequest: () =>
				vi
					.spyOn(axiosInstance, "patch")
					.mockResolvedValueOnce({ data: { message: "Canceled." } }),
			run: (queryClient) =>
				new MutationObserver(
					queryClient,
					cancelFoundationBuild(queryClient, foundationId),
				).mutate(MockFoundationRunningApplyBuild.id),
			request: [
				`${foundationPath}/builds/${MockFoundationRunningApplyBuild.id}/cancel`,
			],
			invalidated: ["list", "detail", "impact", "builds", "build"],
		},
		{
			name: "reconcileFoundation",
			mockRequest: () =>
				vi
					.spyOn(axiosInstance, "post")
					.mockResolvedValueOnce({ data: MockFoundation }),
			run: (queryClient) =>
				new MutationObserver(
					queryClient,
					reconcileFoundation(queryClient, foundationId),
				).mutate({}),
			request: [`${foundationPath}/reconcile`, {}],
			invalidated: ["list", "detail", "impact"],
		},
		{
			name: "deleteFoundation that queues a Destroy",
			mockRequest: () =>
				vi.spyOn(axiosInstance, "delete").mockResolvedValueOnce({
					status: 202,
					data: mockDeletingDestroyBuild,
				}),
			run: (queryClient) =>
				new MutationObserver(queryClient, deleteFoundation(queryClient)).mutate(
					MockFoundation,
				),
			request: [foundationPath],
			invalidated: ["list", "detail", "impact", "builds", "build"],
		},
	])(
		"$name sends the request and refreshes the affected queries",
		async ({ mockRequest, run, request, invalidated }) => {
			const queryClient = createSeededQueryClient();
			const sendRequest = mockRequest();

			await run(queryClient);

			expect(sendRequest).toHaveBeenCalledWith(...request);
			expect(invalidatedKeyNames(queryClient)).toEqual(invalidated);
		},
	);

	it.each<{ status: number; invalidated: (keyof typeof keys)[] }>([
		{
			status: 409,
			invalidated: ["list", "detail", "impact", "builds", "build"],
		},
		{ status: 400, invalidated: [] },
	])(
		"createFoundationBuild refreshes the foundation after a $status only on a conflict",
		async ({ status, invalidated }) => {
			const queryClient = createSeededQueryClient();
			vi.spyOn(axiosInstance, "post").mockRejectedValueOnce({
				isAxiosError: true,
				status,
				response: { status, data: { message: "Rejected." } },
			});

			await new MutationObserver(
				queryClient,
				createFoundationBuild(queryClient, foundationId),
			)
				.mutate({ action: "apply" })
				.catch(() => {});

			const invalidatedKeys = Object.entries(keys)
				.filter(([, queryKey]) => isInvalidated(queryClient, queryKey))
				.map(([name]) => name);
			expect(invalidatedKeys).toEqual(invalidated);
		},
	);

	it("drops the caches of a foundation deleted right away", async () => {
		const queryClient = createSeededQueryClient();
		const templateKeys = seedTemplateQueries(queryClient);
		vi.spyOn(axiosInstance, "delete").mockResolvedValueOnce({ status: 204 });

		const destroyBuild = await new MutationObserver(
			queryClient,
			deleteFoundation(queryClient),
		).mutate(MockFoundation);

		expect(destroyBuild).toBeUndefined();
		for (const queryKey of [
			keys.detail,
			keys.impact,
			keys.versions,
			keys.version,
			keys.builds,
			keys.build,
			keys.snapshots,
		]) {
			expect(queryClient.getQueryState(queryKey)).toBeUndefined();
		}
		for (const queryKey of [keys.list, templateKeys.byId, templateKeys.list]) {
			expect(isInvalidated(queryClient, queryKey)).toBe(true);
		}
	});

	it.each<{
		name: string;
		mockRequest: () => MockInstance;
		run: (queryClient: QueryClient) => Promise<unknown>;
		request: unknown[];
	}>([
		{
			name: "attachTemplateFoundation",
			mockRequest: () =>
				vi
					.spyOn(axiosInstance, "put")
					.mockResolvedValueOnce({ data: MockTemplate }),
			run: (queryClient) =>
				new MutationObserver(
					queryClient,
					attachTemplateFoundation(queryClient),
				).mutate({ templateId: MockTemplate.id, foundationId }),
			request: [
				`/api/experimental/templates/${MockTemplate.id}/foundation`,
				{ foundation_id: foundationId },
			],
		},
		{
			name: "detachTemplateFoundation",
			mockRequest: () =>
				vi
					.spyOn(axiosInstance, "delete")
					.mockResolvedValueOnce({ data: MockTemplate }),
			run: (queryClient) =>
				new MutationObserver(
					queryClient,
					detachTemplateFoundation(queryClient),
				).mutate(MockTemplate.id),
			request: [`/api/experimental/templates/${MockTemplate.id}/foundation`],
		},
	])(
		"$name refreshes the template and every foundation",
		async ({ mockRequest, run, request }) => {
			const queryClient = createSeededQueryClient();
			const otherFoundationKey = foundation(
				MockFoundationNeverApplied.id,
			).queryKey;
			queryClient.setQueryData(otherFoundationKey, MockFoundationNeverApplied);
			const templateKeys = seedTemplateQueries(queryClient);
			const sendRequest = mockRequest();

			await run(queryClient);

			expect(sendRequest).toHaveBeenCalledWith(...request);
			for (const queryKey of [
				keys.detail,
				keys.impact,
				keys.list,
				keys.switchImpact,
				otherFoundationKey,
				...Object.values(templateKeys),
			]) {
				expect(isInvalidated(queryClient, queryKey)).toBe(true);
			}
		},
	);

	it("does not reassess the switch a template just made", async () => {
		const queryClient = createSeededQueryClient();
		const unsubscribe = new QueryObserver(queryClient, {
			...templateFoundationSwitchImpact(
				MockTemplate.id,
				MockFoundationNeverApplied.id,
			),
			staleTime: Number.POSITIVE_INFINITY,
		}).subscribe(() => {});
		const get = vi.spyOn(axiosInstance, "get");
		vi.spyOn(axiosInstance, "put").mockResolvedValueOnce({
			data: MockTemplate,
		});

		await new MutationObserver(
			queryClient,
			attachTemplateFoundation(queryClient),
		).mutate({
			templateId: MockTemplate.id,
			foundationId: MockFoundationNeverApplied.id,
		});

		expect(isInvalidated(queryClient, keys.switchImpact)).toBe(true);
		expect(get).not.toHaveBeenCalled();
		unsubscribe();
	});

	it("downloads a build's Terraform state as a file", async () => {
		const state = new Blob(['{"version":4}'], { type: "application/json" });
		const get = vi
			.spyOn(axiosInstance, "get")
			.mockResolvedValueOnce({ data: state });

		const result = await new MutationObserver(
			createSeededQueryClient(),
			downloadFoundationBuildState(foundationId),
		).mutate(MockFoundationBuild.id);

		expect(result).toBe(state);
		expect(get).toHaveBeenCalledWith(
			`${foundationPath}/builds/${MockFoundationBuild.id}/state`,
			{ responseType: "blob" },
		);
	});
});

describe("invalidateFinishedFoundationBuild", () => {
	it.each<{
		name: string;
		build: FoundationBuild;
		invalidated: (keyof typeof keys)[];
	}>([
		{
			name: "a Plan",
			build: MockFoundationPlanBuild,
			invalidated: ["list", "detail", "impact", "builds", "build"],
		},
		{
			name: "an Apply",
			build: MockFoundationBuild,
			invalidated: [
				"list",
				"detail",
				"impact",
				"builds",
				"build",
				"snapshots",
				"switchImpact",
			],
		},
		{
			name: "a Destroy",
			build: { ...MockFoundationBuild, action: "destroy" },
			invalidated: [
				"list",
				"detail",
				"impact",
				"builds",
				"build",
				"snapshots",
				"switchImpact",
			],
		},
	])(
		"refreshes what $name changed when it finishes",
		async ({ build, invalidated }) => {
			const queryClient = createSeededQueryClient();
			const templateKeys = seedTemplateQueries(queryClient);

			await invalidateFinishedFoundationBuild(queryClient, build);

			expect(invalidatedKeyNames(queryClient)).toEqual(invalidated);
			for (const queryKey of Object.values(templateKeys)) {
				expect(isInvalidated(queryClient, queryKey)).toBe(false);
			}
		},
	);

	it("refreshes the templates a deleting Destroy detaches", async () => {
		const queryClient = createSeededQueryClient();
		const templateKeys = seedTemplateQueries(queryClient);

		await invalidateFinishedFoundationBuild(
			queryClient,
			mockDeletingDestroyBuild,
		);

		expect(isInvalidated(queryClient, templateKeys.byId)).toBe(true);
		expect(isInvalidated(queryClient, templateKeys.list)).toBe(true);
	});
});
