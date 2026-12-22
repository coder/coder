import { renderHook, waitFor } from "@testing-library/react";
import { onlineManager, QueryClient, QueryClientProvider } from "react-query";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { API } from "#/api/api";
import { organizationChatModelsKey } from "#/api/queries/chats";
import type { OrganizationChatModelsResponse } from "#/api/typesGenerated";
import {
	MockChatModel,
	MockChatModelProviderDescriptor,
} from "#/testHelpers/chatModels";
import { createDeferred } from "#/testHelpers/deferred";
import { mockAxiosError } from "#/testHelpers/entities";
import { useOrganizationChatModels } from "./useOrganizationChatModels";

const createClient = () => {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	onTestFinished(() => client.clear());
	return client;
};

const renderModels = (ids: string[], client = createClient()) =>
	renderHook(useOrganizationChatModels, {
		initialProps: ids,
		wrapper: ({ children }) => (
			<QueryClientProvider client={client}>{children}</QueryClientProvider>
		),
	});

const modelsResponse = (
	organizationId: string,
): OrganizationChatModelsResponse => ({
	models: [
		{
			...MockChatModel,
			id: `model-${organizationId}`,
			organization_id: organizationId,
		},
	],
	providers: [MockChatModelProviderDescriptor],
	unsupported_providers: [],
});

const mockGetChatModels = () =>
	vi
		.spyOn(API.experimental, "getChatModels")
		.mockImplementation(async (id) => modelsResponse(id));

afterEach(() => {
	vi.restoreAllMocks();
});

describe("useOrganizationChatModels", () => {
	it("keeps each organization's models and reuses fresh cache", async () => {
		const getChatModels = mockGetChatModels();
		const client = createClient();
		const ids = ["organization-1", "organization-2"];
		const first = renderModels(ids, client);
		await waitFor(() => expect(first.result.current.isLoading).toBe(false));

		expect(first.result.current.models).toEqual([
			...modelsResponse("organization-1").models,
			...modelsResponse("organization-2").models,
		]);
		expect(getChatModels).toHaveBeenCalledTimes(2);
		expect(getChatModels).toHaveBeenCalledWith("organization-1");
		expect(getChatModels).toHaveBeenCalledWith("organization-2");

		first.rerender(ids);
		expect(getChatModels).toHaveBeenCalledTimes(2);
		first.unmount();

		const second = renderModels(ids, client);
		expect(second.result.current.isLoading).toBe(false);
		expect(second.result.current.models).toHaveLength(2);
		expect(getChatModels).toHaveBeenCalledTimes(2);
	});

	it("stays pending offline and until every organization request settles", async () => {
		const secondResponse = createDeferred<OrganizationChatModelsResponse>();
		vi.spyOn(API.experimental, "getChatModels").mockImplementation(
			async (organizationId) =>
				organizationId === "organization-1"
					? modelsResponse("organization-1")
					: secondResponse.promise,
		);
		const wasOnline = onlineManager.isOnline();
		onTestFinished(() => onlineManager.setOnline(wasOnline));
		onlineManager.setOnline(false);
		const { result } = renderModels(["organization-1", "organization-2"]);
		expect(result.current.isLoading).toBe(false);
		expect(result.current.isPending).toBe(true);
		expect(result.current.isFetched).toBe(false);
		onlineManager.setOnline(true);

		await waitFor(() =>
			expect(result.current.models).toEqual(
				modelsResponse("organization-1").models,
			),
		);
		expect(result.current.isLoading).toBe(true);
		expect(result.current.isFetched).toBe(false);

		secondResponse.resolve(modelsResponse("organization-2"));
		await waitFor(() => expect(result.current.isLoading).toBe(false));
		expect(result.current.isFetched).toBe(true);
		expect(result.current.isPending).toBe(false);
		expect(result.current.models).toHaveLength(2);
	});

	it("loads ACL-readable models without organization model permission", async () => {
		vi.spyOn(API, "checkAuthorization").mockImplementation(async ({ checks }) =>
			Object.fromEntries(Object.keys(checks).map((key) => [key, false])),
		);
		const getChatModels = mockGetChatModels();

		const { result } = renderModels(["organization-1"]);

		await waitFor(() => expect(result.current.isLoading).toBe(false));
		expect(result.current.models).toEqual(
			modelsResponse("organization-1").models,
		);
		expect(result.current.error).toBeNull();
		expect(result.current.partialError).toBeNull();
		expect(getChatModels).toHaveBeenCalledOnce();
		expect(getChatModels).toHaveBeenCalledWith("organization-1");
		expect(API.checkAuthorization).not.toHaveBeenCalled();
	});

	it("keeps cached models but uses fresh provider availability on partial failure", async () => {
		vi.spyOn(API.experimental, "getChatModels").mockImplementation(
			async (id) => {
				if (id !== "fresh") throw mockAxiosError({ status: 500 });
				return modelsResponse(id);
			},
		);
		const client = createClient();
		client.setQueryData(
			organizationChatModelsKey("cached"),
			{
				...modelsResponse("cached"),
				providers: [
					{ ...MockChatModelProviderDescriptor, available: false },
					{ ...MockChatModelProviderDescriptor, id: "stale-only-provider" },
				],
			},
			{ updatedAt: 1 },
		);

		const { result, rerender } = renderModels(
			["fresh", "cached", "missing"],
			client,
		);

		await waitFor(() => expect(result.current.isFetching).toBe(false));
		expect(result.current.providers).toEqual([MockChatModelProviderDescriptor]);
		expect(result.current.models).toEqual([
			...modelsResponse("fresh").models,
			...modelsResponse("cached").models,
		]);
		expect(result.current.error).toBeNull();
		expect(result.current.partialError).not.toBeNull();
		expect(result.current.isFetched).toBe(true);

		rerender(["cached", "fresh", "missing"]);
		expect(result.current.providers).toEqual([MockChatModelProviderDescriptor]);
	});

	it("reports a blocking error when no organization returns data", async () => {
		vi.spyOn(API.experimental, "getChatModels").mockRejectedValue(
			mockAxiosError({ status: 500 }),
		);

		const { result } = renderModels(["organization-1", "organization-2"]);

		await waitFor(() => expect(result.current.isLoading).toBe(false));
		expect(result.current.models).toEqual([]);
		expect(result.current.error).not.toBeNull();
		expect(result.current.partialError).toBeNull();
	});
});
