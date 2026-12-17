import { MutationObserver, QueryClient } from "react-query";
import { API } from "#/api/api";
import {
	MockOrganization,
	MockOrganization2,
	mockAxiosError,
} from "#/testHelpers/entities";
import {
	MockFoundation,
	MockFoundationVersion,
} from "#/testHelpers/foundations";
import {
	createFoundation,
	deleteFoundation,
	foundationBuildKey,
	foundationKey,
	foundationsByOrganizationKey,
	foundationVersionsKey,
	pushFoundationVersion,
	updateFoundation,
} from "./foundations";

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
