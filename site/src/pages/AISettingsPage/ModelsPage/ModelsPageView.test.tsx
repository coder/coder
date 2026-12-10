import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter, useSearchParams } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { useFilter } from "#/components/Filter/Filter";
import {
	MockDefaultOrganization,
	MockOrganization2,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import ModelsPageView from "./ModelsPageView";
import { OrganizationModelsContext } from "./organizationModels";
import {
	MockAnthropicProviderStateInTwoOrganizations,
	MockBedrockProviderState,
	MockModelAIProviders,
	MockOpenAIProviderState,
	mockAIModelGPT5,
	mockAIModelTwoAgentConfigs,
	mockBedrockClaude,
	mockClaude,
	mockDisabledModel,
	mockGPT5,
	mockSecondOrganizationClaude,
} from "./testFixtures";

const ModelsPageViewWithFilter: React.FC<
	Partial<React.ComponentProps<typeof ModelsPageView>>
> = (overrides) => {
	const [searchParams, setSearchParams] = useSearchParams();
	const filter = useFilter({
		searchParams,
		onSearchParamsChange: setSearchParams,
	});
	return (
		<ModelsPageView
			filter={filter}
			showOrganizations
			isLoading={false}
			loadError={null}
			modelsFailed={false}
			partialError={null}
			models={[
				mockClaude,
				mockDisabledModel,
				mockGPT5,
				mockBedrockClaude,
				mockSecondOrganizationClaude,
			]}
			isAdminView={false}
			aiModels={[]}
			providerStates={[
				MockOpenAIProviderState,
				MockAnthropicProviderStateInTwoOrganizations,
				MockBedrockProviderState,
			]}
			providerTypeByID={
				new Map([
					["prov-openai", "openai"],
					["prov-anthropic", "anthropic"],
					["prov-bedrock", "bedrock"],
				])
			}
			providerNameByID={
				new Map(
					MockModelAIProviders.map((provider) => [provider.id, provider.name]),
				)
			}
			organizationFilterMatchesNone={false}
			addModelOrganization={MockDefaultOrganization}
			{...overrides}
		/>
	);
};

const renderModelsPageView = (
	initialEntry = "/ai/settings/models",
	overrides: Partial<React.ComponentProps<typeof ModelsPageView>> = {},
) => {
	const element = (
		<OrganizationModelsContext.Provider
			value={{
				organization: MockDefaultOrganization,
				accessibleOrganizations: [MockDefaultOrganization, MockOrganization2],
				permissions: MockOrganizationPermissions,
				requestedOrganizationDenied: false,
			}}
		>
			<ModelsPageViewWithFilter {...overrides} />
		</OrganizationModelsContext.Provider>
	);

	return renderWithRouter(
		createMemoryRouter(
			[
				{ path: "/ai/settings/models", element },
				{ path: "/ai/settings/models/:modelId", element },
				{ path: "/ai/settings/models/governance/:aiModelId", element },
			],
			{ initialEntries: [initialEntry] },
		),
	);
};

afterEach(() => {
	vi.restoreAllMocks();
});

describe("ModelsPageView", () => {
	it("commits the provider chosen in the filter to the URL", async () => {
		vi.spyOn(API, "getAIProviders").mockResolvedValue(MockModelAIProviders);
		const user = userEvent.setup();
		const { router } = renderModelsPageView();

		await user.type(
			screen.getByRole("combobox", { name: "Search and filter models…" }),
			"provider:",
		);
		await user.click(await screen.findByRole("option", { name: "Anthropic" }));

		await waitFor(() =>
			expect(
				new URLSearchParams(router.state.location.search).get("filter"),
			).toBe("provider:anthropic"),
		);
	});

	it("commits the state chosen in the filter to the URL in admin view", async () => {
		const user = userEvent.setup();
		const { router } = renderModelsPageView("/ai/settings/models", {
			isAdminView: true,
			models: [],
			aiModels: [mockAIModelGPT5],
		});

		await user.type(
			screen.getByRole("combobox", { name: "Search and filter models…" }),
			"state:",
		);
		await user.click(await screen.findByRole("option", { name: "Retired" }));

		await waitFor(() =>
			expect(
				new URLSearchParams(router.state.location.search).get("filter"),
			).toBe("state:retired"),
		);
	});

	it("opens a model in its own organization and keeps the filter", async () => {
		const user = userEvent.setup();
		const { router } = renderModelsPageView(
			`/ai/settings/models?filter=${encodeURIComponent("provider:anthropic")}`,
		);

		await user.click(screen.getByRole("button", { name: /Claude Opus 4\.1/ }));

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/ai/settings/models/${mockSecondOrganizationClaude.id}`,
			),
		);
		const params = new URLSearchParams(router.state.location.search);
		expect(params.get("org")).toBe(MockOrganization2.name);
		expect(params.get("filter")).toBe("provider:anthropic");
	});

	it("opens an AI Governance model in its own organization and keeps the filter", async () => {
		const secondOrganizationModel = {
			...mockAIModelGPT5,
			id: "ai-model-org-2",
			organization_id: MockOrganization2.id,
		};
		const user = userEvent.setup();
		const { router } = renderModelsPageView(
			`/ai/settings/models?filter=${encodeURIComponent("provider:openai")}`,
			{ isAdminView: true, models: [], aiModels: [secondOrganizationModel] },
		);

		await user.click(
			screen.getByRole("button", {
				name: new RegExp(mockAIModelGPT5.display_name),
			}),
		);

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/ai/settings/models/governance/${secondOrganizationModel.id}`,
			),
		);
		const params = new URLSearchParams(router.state.location.search);
		expect(params.get("org")).toBe(MockOrganization2.name);
		expect(params.get("filter")).toBe("provider:openai");
	});

	it("shows a model whose organization price was removed as not configured", () => {
		const priceRemovedModel = {
			...mockAIModelGPT5,
			org_price: {
				input_price: null,
				output_price: null,
				cache_read_price: null,
				cache_write_price: null,
			},
			price_source: "none" as const,
		};
		renderModelsPageView("/ai/settings/models", {
			isAdminView: true,
			models: [],
			aiModels: [priceRemovedModel],
		});

		expect(screen.getByText("Not configured")).toBeInTheDocument();
		expect(screen.queryByText("Configured")).not.toBeInTheDocument();
	});

	it("applies the filter to AI Governance models in admin view", () => {
		renderModelsPageView(
			`/ai/settings/models?filter=${encodeURIComponent("two agent")}`,
			{
				isAdminView: true,
				models: [],
				aiModels: [mockAIModelGPT5, mockAIModelTwoAgentConfigs],
			},
		);

		expect(
			screen.getByText(mockAIModelTwoAgentConfigs.display_name),
		).toBeInTheDocument();
		expect(
			screen.queryByText(mockAIModelGPT5.display_name),
		).not.toBeInTheDocument();
	});
});
