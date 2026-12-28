import { renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { MockChatModel } from "#/testHelpers/chatModels";
import {
	MockDefaultOrganization,
	MockNoOrganizationPermissions,
	MockOrganization2,
} from "#/testHelpers/entities";
import {
	addModelOrganizationFor,
	organizationAddModelPath,
	organizationModelsPath,
	selectModelOrganization,
	useAccessibleModelOrganizations,
} from "./organizationModels";

const createQueryWrapper = () => {
	const queryClient = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	const wrapper = ({ children }: React.PropsWithChildren) => (
		<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
	);
	return { queryClient, wrapper };
};

afterEach(() => {
	vi.restoreAllMocks();
});

describe("selectModelOrganization", () => {
	const organizations = [MockDefaultOrganization, MockOrganization2];

	it("falls back only when no organization is requested", () => {
		expect(selectModelOrganization(organizations, null)).toEqual({
			organization: MockDefaultOrganization,
			requestedOrganizationDenied: false,
		});
		expect(
			selectModelOrganization(
				organizations.map((organization) => ({
					...organization,
					is_default: false,
				})),
				null,
			).organization?.id,
		).toBe(MockDefaultOrganization.id);
		expect(selectModelOrganization([], null)).toEqual({
			organization: undefined,
			requestedOrganizationDenied: false,
		});
	});

	it("uses exactly the requested accessible organization", () => {
		expect(
			selectModelOrganization(organizations, MockOrganization2.name),
		).toEqual({
			organization: MockOrganization2,
			requestedOrganizationDenied: false,
		});
	});

	it("marks a requested missing organization as denied", () => {
		expect(selectModelOrganization(organizations, "missing")).toEqual({
			organization: MockDefaultOrganization,
			requestedOrganizationDenied: true,
		});
	});

	it("builds an organization-scoped models path", () => {
		expect(organizationModelsPath(MockOrganization2)).toBe(
			`/ai/settings/models?org=${MockOrganization2.name}`,
		);
	});

	it("preserves auxiliary parameters in organization model paths", () => {
		const params = new URLSearchParams({
			provider: "openai",
			duplicate: "model-id",
		});

		expect(organizationAddModelPath(MockOrganization2, params)).toBe(
			`/ai/settings/models/add?provider=openai&duplicate=model-id&org=${MockOrganization2.name}`,
		);
	});
});

describe("addModelOrganizationFor", () => {
	const aiGovernanceOnly = {
		...MockNoOrganizationPermissions,
		viewAIModelConfigs: true,
		createAIModelConfigs: true,
	};
	const coderAgentsOnly = {
		...MockNoOrganizationPermissions,
		createChatModelConfigs: true,
	};

	it.each([
		{
			name: "AI Governance create with aibridge",
			permissions: aiGovernanceOnly,
			aiGovernanceEnabled: true,
			expected: MockDefaultOrganization,
		},
		{
			name: "AI Governance create without aibridge",
			permissions: aiGovernanceOnly,
			aiGovernanceEnabled: false,
			expected: undefined,
		},
		{
			name: "Coder Agents create without aibridge",
			permissions: coderAgentsOnly,
			aiGovernanceEnabled: false,
			expected: MockDefaultOrganization,
		},
	])(
		"offers Add model for $name",
		({ permissions, aiGovernanceEnabled, expected }) => {
			expect(
				addModelOrganizationFor(
					MockDefaultOrganization,
					permissions,
					[MockDefaultOrganization],
					{ [MockDefaultOrganization.id]: permissions },
					aiGovernanceEnabled,
				),
			).toBe(expected);
		},
	);
});

describe("useAccessibleModelOrganizations", () => {
	it("excludes successful empty collection reads without model permissions", async () => {
		vi.spyOn(API, "checkAuthorization").mockResolvedValue({});
		const getChatModels = vi
			.spyOn(API.experimental, "getChatModels")
			.mockImplementation(async (_organizationId) => ({
				models: [],
				providers: [],
				unsupported_providers: [],
			}));
		const { queryClient, wrapper } = createQueryWrapper();
		const { result, unmount } = renderHook(
			() =>
				useAccessibleModelOrganizations([
					MockDefaultOrganization,
					MockOrganization2,
				]),
			{ wrapper },
		);

		await waitFor(() => expect(result.current.isLoading).toBe(false));
		expect(result.current.organizations).toEqual([]);
		expect(getChatModels).toHaveBeenCalledTimes(2);

		unmount();
		queryClient.clear();
	});

	it("includes organization-level model access without readable rows", async () => {
		vi.spyOn(API, "checkAuthorization").mockResolvedValue({
			[`${MockDefaultOrganization.id}.viewChatModelConfigs`]: true,
		});
		vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
			models: [],
			providers: [],
			unsupported_providers: [],
		});
		const { queryClient, wrapper } = createQueryWrapper();
		const { result, unmount } = renderHook(
			() =>
				useAccessibleModelOrganizations([
					MockDefaultOrganization,
					MockOrganization2,
				]),
			{ wrapper },
		);

		await waitFor(() => expect(result.current.isLoading).toBe(false));
		expect(result.current.organizations).toEqual([MockDefaultOrganization]);

		unmount();
		queryClient.clear();
	});

	it.each([
		{ aiGovernanceEnabled: true, expected: [MockDefaultOrganization] },
		{ aiGovernanceEnabled: false, expected: [] },
	])(
		"lists AI Governance read access when aibridge is $aiGovernanceEnabled",
		async ({ aiGovernanceEnabled, expected }) => {
			vi.spyOn(API, "checkAuthorization").mockResolvedValue({
				[`${MockDefaultOrganization.id}.viewAIModelConfigs`]: true,
			});
			vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
				models: [],
				providers: [],
				unsupported_providers: [],
			});
			const { queryClient, wrapper } = createQueryWrapper();
			const { result, unmount } = renderHook(
				() =>
					useAccessibleModelOrganizations(
						[MockDefaultOrganization, MockOrganization2],
						aiGovernanceEnabled,
					),
				{ wrapper },
			);

			await waitFor(() => expect(result.current.isLoading).toBe(false));
			expect(result.current.organizations).toEqual(expected);

			unmount();
			queryClient.clear();
		},
	);

	it("includes ACL-filtered readable model rows without collection access", async () => {
		vi.spyOn(API, "checkAuthorization").mockResolvedValue({});
		vi.spyOn(API.experimental, "getChatModels").mockImplementation(
			async (organizationId) => ({
				models:
					organizationId === MockDefaultOrganization.id
						? [
								{
									...MockChatModel,
									organization_id: organizationId,
								},
							]
						: [],
				providers: [],
				unsupported_providers: [],
			}),
		);
		const { queryClient, wrapper } = createQueryWrapper();
		const { result, unmount } = renderHook(
			() =>
				useAccessibleModelOrganizations([
					MockDefaultOrganization,
					MockOrganization2,
				]),
			{ wrapper },
		);

		await waitFor(() => expect(result.current.isLoading).toBe(false));
		expect(result.current.organizations).toEqual([MockDefaultOrganization]);

		unmount();
		queryClient.clear();
	});

	it("keeps accessible organization data when another request fails", async () => {
		vi.spyOn(API, "checkAuthorization").mockResolvedValue({
			[`${MockDefaultOrganization.id}.viewChatModelConfigs`]: true,
		});
		vi.spyOn(API.experimental, "getChatModels").mockImplementation(
			async (organizationId) => {
				if (organizationId === MockOrganization2.id) {
					throw new Error("Failed to load organization");
				}
				return { models: [], providers: [], unsupported_providers: [] };
			},
		);
		const { queryClient, wrapper } = createQueryWrapper();
		const { result, unmount } = renderHook(
			() =>
				useAccessibleModelOrganizations([
					MockDefaultOrganization,
					MockOrganization2,
				]),
			{ wrapper },
		);

		await waitFor(() => expect(result.current.isLoading).toBe(false));
		expect(result.current.organizations).toEqual([MockDefaultOrganization]);
		expect(result.current.error).toBeNull();
		expect(result.current.partialError).toEqual(
			new Error("Failed to load organization"),
		);

		unmount();
		queryClient.clear();
	});
});
