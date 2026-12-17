import { MutationObserver, QueryClient } from "react-query";
import { API } from "#/api/api";
import type { Template } from "#/api/typesGenerated";
import {
	MockOrganization,
	MockOrganization2,
	mockApiError,
	mockAxiosError,
} from "#/testHelpers/entities";
import {
	MockAttachedTemplate,
	MockFoundation,
	MockFoundationApplyBuild,
	MockFoundationPlanBuild,
	MockFoundationVersion,
	MockNetworkFoundation,
} from "#/testHelpers/foundations";
import {
	cancelFoundationBuild,
	createFoundation,
	createFoundationApply,
	createFoundationDestroy,
	createFoundationPlan,
	deleteFoundation,
	foundationBuildKey,
	foundationKey,
	foundationsByOrganizationKey,
	foundationVersionKey,
	foundationVersionsKey,
	latestFoundationBuildsKey,
	pushFoundationVersion,
	updateFoundation,
	updateTemplateFoundation,
} from "./foundations";
import {
	getTemplatesQueryKey,
	templateByNameKey,
	templateKey,
} from "./templates";

describe("createFoundation", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("invalidates the foundation list of its organization only", async () => {
		const queryClient = new QueryClient();
		const listKey = foundationsByOrganizationKey(MockOrganization.name);
		const otherListKey = foundationsByOrganizationKey(MockOrganization2.name);
		queryClient.setQueryData(listKey, []);
		queryClient.setQueryData(otherListKey, []);
		vi.spyOn(API.experimental, "createFoundation").mockResolvedValue(
			MockFoundation,
		);

		await new MutationObserver(
			queryClient,
			createFoundation(queryClient),
		).mutate({
			organization: MockOrganization.name,
			request: { name: MockFoundation.name },
		});

		expect(queryClient.getQueryState(listKey)?.isInvalidated).toBe(true);
		expect(queryClient.getQueryState(otherListKey)?.isInvalidated).toBe(false);
	});
});

describe("updateFoundation", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("invalidates the list and the foundation under its URL name", async () => {
		const queryClient = new QueryClient();
		const listKey = foundationsByOrganizationKey(MockOrganization.name);
		const key = foundationKey(MockOrganization.name, MockFoundation.name);
		const otherKey = foundationKey(MockOrganization.name, "network");
		queryClient.setQueryData(listKey, []);
		queryClient.setQueryData(key, MockFoundation);
		queryClient.setQueryData(otherKey, MockFoundation);
		vi.spyOn(API.experimental, "updateFoundation").mockResolvedValue(
			MockFoundation,
		);

		await new MutationObserver(
			queryClient,
			updateFoundation(queryClient),
		).mutate({
			organization: MockOrganization.name,
			foundation: MockFoundation.name,
			request: { description: "Egress policy" },
		});

		expect(queryClient.getQueryState(listKey)?.isInvalidated).toBe(true);
		expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);
		expect(queryClient.getQueryState(otherKey)?.isInvalidated).toBe(false);
	});

	it("reads a renamed foundation under its new name", async () => {
		const queryClient = new QueryClient();
		const oldKey = foundationKey(MockOrganization.name, MockFoundation.name);
		const renamedKey = foundationKey(MockOrganization.name, "platform");
		queryClient.setQueryData(oldKey, MockFoundation);
		queryClient.setQueryData(renamedKey, MockFoundation);
		vi.spyOn(API.experimental, "updateFoundation").mockResolvedValue({
			...MockFoundation,
			name: "platform",
		});

		await new MutationObserver(
			queryClient,
			updateFoundation(queryClient),
		).mutate({
			organization: MockOrganization.name,
			foundation: MockFoundation.name,
			request: { name: "platform" },
		});

		expect(queryClient.getQueryState(renamedKey)?.isInvalidated).toBe(true);
		expect(queryClient.getQueryState(oldKey)?.isInvalidated).toBe(false);
	});
});

describe("deleteFoundation", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("invalidates the foundation list of its organization", async () => {
		const queryClient = new QueryClient();
		const listKey = foundationsByOrganizationKey(MockOrganization.name);
		const otherListKey = foundationsByOrganizationKey(MockOrganization2.name);
		queryClient.setQueryData(listKey, []);
		queryClient.setQueryData(otherListKey, []);
		vi.spyOn(API.experimental, "deleteFoundation").mockResolvedValue();

		await new MutationObserver(
			queryClient,
			deleteFoundation(queryClient),
		).mutate({
			organization: MockOrganization.name,
			foundation: MockFoundation.name,
			options: {},
		});

		expect(queryClient.getQueryState(listKey)?.isInvalidated).toBe(true);
		expect(queryClient.getQueryState(otherListKey)?.isInvalidated).toBe(false);
	});

	it("reads the foundation again when the delete is refused", async () => {
		const queryClient = new QueryClient();
		const key = foundationKey(MockOrganization.name, MockFoundation.name);
		const otherKey = foundationKey(MockOrganization.name, "network");
		queryClient.setQueryData(key, MockFoundation);
		queryClient.setQueryData(otherKey, MockFoundation);
		vi.spyOn(API.experimental, "deleteFoundation").mockRejectedValue(
			mockAxiosError({ status: 409, message: "Templates are attached." }),
		);

		await expect(
			new MutationObserver(queryClient, deleteFoundation(queryClient)).mutate({
				organization: MockOrganization.name,
				foundation: MockFoundation.name,
				options: {},
			}),
		).rejects.toThrow("Templates are attached.");

		expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);
		expect(queryClient.getQueryState(otherKey)?.isInvalidated).toBe(false);
	});
});

describe("pushFoundationVersion", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("invalidates the foundation and its versions", async () => {
		const queryClient = new QueryClient();
		const key = foundationKey(MockOrganization.name, MockFoundation.name);
		const versionsKey = foundationVersionsKey(
			MockOrganization.name,
			MockFoundation.name,
		);
		const buildKey = foundationBuildKey(
			MockOrganization.name,
			MockFoundation.name,
			"14",
		);
		const otherVersionsKey = foundationVersionsKey(
			MockOrganization.name,
			"network",
		);
		for (const queryKey of [key, versionsKey, buildKey, otherVersionsKey]) {
			queryClient.setQueryData(queryKey, {});
		}
		vi.spyOn(API, "uploadFile").mockResolvedValue({ hash: "new-file" });
		vi.spyOn(API.experimental, "createFoundationVersion").mockResolvedValue(
			MockFoundationVersion,
		);

		await new MutationObserver(
			queryClient,
			pushFoundationVersion(queryClient),
		).mutate({
			organization: MockOrganization.name,
			foundation: MockFoundation.name,
			files: { "main.tf": "" },
			base: undefined,
			movedFrom: new Map(),
			request: {},
		});

		expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);
		expect(queryClient.getQueryState(versionsKey)?.isInvalidated).toBe(true);
		expect(queryClient.getQueryState(buildKey)?.isInvalidated).toBe(false);
		expect(queryClient.getQueryState(otherVersionsKey)?.isInvalidated).toBe(
			false,
		);
	});
});

describe("foundation build mutations", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	const organization = MockOrganization.name;
	const name = MockFoundation.name;

	const invalidated = [
		foundationKey(organization, name),
		foundationBuildKey(organization, name, MockFoundationPlanBuild.id),
		latestFoundationBuildsKey(organization, name),
	];
	const kept = [
		foundationVersionKey(organization, name, MockFoundationVersion.id),
		foundationKey(organization, "other"),
		foundationBuildKey(organization, "other", MockFoundationPlanBuild.id),
		latestFoundationBuildsKey(organization, "other"),
	];

	const seededQueryClient = () => {
		const queryClient = new QueryClient();
		for (const key of [...invalidated, ...kept]) {
			queryClient.setQueryData(key, {});
		}
		return queryClient;
	};

	const expectBuildsInvalidated = (queryClient: QueryClient) => {
		for (const key of invalidated) {
			expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);
		}
		for (const key of kept) {
			expect(queryClient.getQueryState(key)?.isInvalidated).toBe(false);
		}
	};

	it("invalidates the foundation and its builds only on a cancel", async () => {
		const queryClient = seededQueryClient();
		vi.spyOn(API.experimental, "cancelFoundationBuild").mockResolvedValue({
			message: "",
		});

		await new MutationObserver(
			queryClient,
			cancelFoundationBuild(queryClient, organization, name),
		).mutate({ buildId: MockFoundationPlanBuild.id, force: false });

		expectBuildsInvalidated(queryClient);
	});

	it("invalidates only the foundation's build lists on a plan", async () => {
		const queryClient = seededQueryClient();
		vi.spyOn(API.experimental, "createFoundationPlan").mockResolvedValue(
			MockFoundationPlanBuild,
		);

		await new MutationObserver(
			queryClient,
			createFoundationPlan(queryClient, organization, name),
		).mutate({ plan_mode: "normal" });

		expect(
			queryClient.getQueryState(latestFoundationBuildsKey(organization, name))
				?.isInvalidated,
		).toBe(true);
		for (const key of [
			foundationKey(organization, name),
			foundationBuildKey(organization, name, MockFoundationPlanBuild.id),
			...kept,
		]) {
			expect(queryClient.getQueryState(key)?.isInvalidated).toBe(false);
		}
	});

	it("invalidates the foundation and its builds only on an apply", async () => {
		const queryClient = seededQueryClient();
		vi.spyOn(API.experimental, "createFoundationApply").mockResolvedValue(
			MockFoundationApplyBuild,
		);

		await new MutationObserver(
			queryClient,
			createFoundationApply(queryClient, organization, name),
		).mutate(MockFoundationPlanBuild.id);

		expectBuildsInvalidated(queryClient);
	});

	it("invalidates the foundation and its builds only on a destroy", async () => {
		const queryClient = seededQueryClient();
		vi.spyOn(API.experimental, "createFoundationDestroy").mockResolvedValue({
			...MockFoundationApplyBuild,
			action: "destroy",
		});

		await new MutationObserver(
			queryClient,
			createFoundationDestroy(queryClient, organization, name),
		).mutate(MockFoundationPlanBuild.id);

		expectBuildsInvalidated(queryClient);
	});
});

describe("updateTemplateFoundation", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it.each<[string, () => Promise<Template>]>([
		["is made", () => Promise.resolve(MockAttachedTemplate)],
		[
			"is refused",
			() =>
				Promise.reject(mockApiError({ message: "Outputs would be dropped." })),
		],
	])(
		"reads the template and both foundations again when the change %s",
		async (_, response) => {
			const queryClient = new QueryClient({
				defaultOptions: { queries: { retry: false } },
			});
			const organization = MockAttachedTemplate.organization_name;
			const changed: [readonly unknown[], unknown][] = [
				[
					templateByNameKey("default", MockAttachedTemplate.name),
					MockAttachedTemplate,
				],
				[templateKey(MockAttachedTemplate.id), MockAttachedTemplate],
				[getTemplatesQueryKey(), [MockAttachedTemplate]],
				[foundationKey(organization, MockFoundation.id), MockFoundation],
				[foundationKey("default", MockFoundation.name), MockFoundation],
				[
					foundationKey(organization, MockNetworkFoundation.id),
					MockNetworkFoundation,
				],
			];
			const unchanged: [readonly unknown[], unknown][] = [
				[
					foundationKey(organization, "test-foundation-other"),
					{ ...MockFoundation, id: "test-foundation-other" },
				],
				[
					foundationBuildKey(organization, MockFoundation.id, "12"),
					MockFoundationApplyBuild,
				],
			];
			for (const [key, data] of [...changed, ...unchanged]) {
				queryClient.setQueryData(key, data);
			}
			vi.spyOn(API.experimental, "updateTemplateFoundation").mockImplementation(
				response,
			);

			await Promise.allSettled([
				new MutationObserver(
					queryClient,
					updateTemplateFoundation(queryClient),
				).mutate({
					template: MockAttachedTemplate,
					templateOrganization: "default",
					foundationId: MockNetworkFoundation.id,
				}),
			]);

			for (const [key] of changed) {
				expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);
			}
			for (const [key] of unchanged) {
				expect(queryClient.getQueryState(key)?.isInvalidated).toBe(false);
			}
		},
	);
});
