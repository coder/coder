import { composeStories } from "@storybook/react-vite";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { createRef } from "react";
import { createMemoryRouter, MemoryRouter, useLocation } from "react-router";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { AppProviders } from "#/AppProviders";
import { API } from "#/api/api";
import {
	organizationSkillPreferencesKey,
	organizationSkills,
} from "#/api/queries/organizationSkills";
import { userSkills } from "#/api/queries/userSkills";
import { preferenceSettingsKey } from "#/api/queries/users";
import type * as TypesGen from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import {
	MockChatQueuedMessage,
	MockMCPServerConfig,
} from "#/testHelpers/chatEntities";
import {
	MockChatProject,
	MockUserPreferenceSettings,
	MockWorkspace,
} from "#/testHelpers/entities";
import { createMockFile } from "#/testHelpers/files";
import {
	createTestQueryClient,
	renderWithRouter,
} from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import {
	MockOrganizationSkillPreferences,
	MockSkill,
} from "#/testHelpers/skills";
import {
	belowMdViewportMediaQuery,
	coarsePointerMediaQuery,
	mobileViewportMediaQuery,
} from "#/utils/mobile";
import type * as speechRecognition from "../hooks/useSpeechRecognition";
import { useSpeechRecognition } from "../hooks/useSpeechRecognition";
import { AgentChatInput, type ChatMessageInputRef } from "./AgentChatInput";
import * as stories from "./AgentChatInput.stories";

vi.mock("#/modules/dashboard/useDashboard", () => ({
	useDashboard: () => ({
		organizations: [],
	}),
}));

vi.mock("../hooks/useSpeechRecognition", async (importOriginal) => {
	const actual = await importOriginal<typeof speechRecognition>();
	return {
		...actual,
		useSpeechRecognition: vi.fn(actual.useSpeechRecognition),
	};
});

const mockedUseSpeechRecognition = vi.mocked(useSpeechRecognition);

// Captured once so repeated stubs within a test wrap the real
// implementation rather than a previous stub.
const originalMatchMedia = window.matchMedia;

const stubViewport = (
	matches: boolean,
	mediaQuery = mobileViewportMediaQuery,
) => {
	vi.stubGlobal("matchMedia", (query: string) => {
		const result = originalMatchMedia(query);
		return query === mediaQuery ? { ...result, matches } : result;
	});
};

const mobileDropdownVariables = [
	"--mobile-dropdown-bottom",
	"--mobile-dropdown-left",
	"--mobile-dropdown-width",
	"--mobile-dropdown-above-composer-bottom",
	"--mobile-dropdown-above-composer-max-height",
];

const modelOptions = [
	{
		id: "model-config-1",
		provider: "openai",
		model: "gpt-4o",
		displayName: "GPT-4o",
	},
] as const;

const inputProps = {
	onSend: vi.fn(),
	isDisabled: false,
	isLoading: false,
	selectedModel: modelOptions[0].id,
	onModelChange: vi.fn(),
	modelOptions,
	modelSelectorPlaceholder: "Select model",
	hasModelOptions: true,
	canConfigureAgentSetup: false,
	initialValue: "",
	onContentChange: vi.fn(),
	planModeEnabled: false,
	onPlanModeToggle: vi.fn(),
	isModelCatalogLoading: false,
} satisfies React.ComponentProps<typeof AgentChatInput>;

const mockSentryMCP: TypesGen.MCPServerConfig = {
	...MockMCPServerConfig,
	id: "mcp-sentry",
	display_name: "Sentry",
	availability: "force_on",
	auth_type: "oauth2",
	auth_connected: true,
};

const mockLinearMCP: TypesGen.MCPServerConfig = {
	...MockMCPServerConfig,
	id: "mcp-linear",
	display_name: "Linear",
	availability: "default_on",
	auth_type: "api_key",
};

const mockGitHubMCP: TypesGen.MCPServerConfig = {
	...MockMCPServerConfig,
	id: "mcp-github",
	display_name: "GitHub",
	availability: "default_on",
	auth_type: "oauth2",
	auth_connected: true,
};

const mockGitHubMCPNeedingAuth: TypesGen.MCPServerConfig = {
	...mockGitHubMCP,
	auth_connected: false,
};

const mockNotionMCP: TypesGen.MCPServerConfig = {
	...MockMCPServerConfig,
	id: "mcp-notion",
	display_name: "Notion",
	availability: "default_on",
	auth_type: "api_key",
};

const mockMCPServers = [mockSentryMCP, mockLinearMCP, mockGitHubMCP];
const mockSelectedMCPServerIds = mockMCPServers.map((server) => server.id);

const { UncheckSelectedWorkspaceFromPicker, LongWorkspaceNameMobile } =
	composeStories(stories);

const renderInput = (children: React.ReactNode) => {
	return render(<AppProviders>{children}</AppProviders>, {
		wrapper: MemoryRouter,
	});
};

it("retries failed favorite loads without closing the model picker", async () => {
	const user = userEvent.setup();
	const getPreferences = vi
		.spyOn(API, "getUserPreferenceSettings")
		.mockRejectedValue(new Error("Offline"));
	render(
		<AppProviders queryClient={createTestQueryClient()}>
			<AgentChatInput {...inputProps} />
		</AppProviders>,
		{ wrapper: MemoryRouter },
	);
	await user.click(screen.getByRole("combobox", { name: "GPT-4o" }));
	const retry = await screen.findByRole("button", {
		name: "Retry loading favorites",
	});
	getPreferences.mockClear().mockResolvedValue({
		...MockUserPreferenceSettings,
		favorite_model_ids: [modelOptions[0].id],
	});
	await user.click(retry);
	expect(getPreferences).toHaveBeenCalledOnce();
	await screen.findByRole("group", { name: "Favorites" });
});

it("saves and removes model favorites across composers without dropping unavailable models", async () => {
	const user = userEvent.setup();
	let preferences: TypesGen.UserPreferenceSettings = MockUserPreferenceSettings;
	vi.spyOn(API, "getUserPreferenceSettings").mockImplementation(
		async () => preferences,
	);
	const update = vi
		.spyOn(API, "updateUserPreferenceSettings")
		.mockImplementation(async (request) => {
			preferences = { ...preferences, ...request };
			return preferences;
		});
	const mount = () => {
		const queryClient = createTestQueryClient();
		return render(
			<AppProviders queryClient={queryClient}>
				<AgentChatInput {...inputProps} />
			</AppProviders>,
			{ wrapper: MemoryRouter },
		);
	};
	const first = mount();
	await user.click(screen.getByRole("combobox", { name: "GPT-4o" }));
	await user.hover(screen.getByRole("option", { name: "GPT-4o" }));
	const star = await screen.findByLabelText("Add to favorites: GPT-4o");
	// Another session starred a model outside this composer's catalog.
	preferences = { ...preferences, favorite_model_ids: ["unavailable"] };
	await user.click(star);
	expect(update).toHaveBeenCalledWith({
		favorite_model_ids: ["unavailable", modelOptions[0].id],
	});
	first.unmount();
	stubViewport(true, coarsePointerMediaQuery);
	mount();
	await user.click(screen.getByRole("combobox", { name: "GPT-4o" }));
	await screen.findByRole("group", { name: "Favorites" });
	await user.click(
		await screen.findByRole("button", {
			name: "Favorite GPT-4o",
			pressed: true,
		}),
	);
	expect(update).toHaveBeenLastCalledWith({
		favorite_model_ids: ["unavailable"],
	});
});

beforeAll(() => {
	Object.defineProperty(Range.prototype, "getBoundingClientRect", {
		configurable: true,
		value: () => new DOMRect(0, 0, 1, 16),
	});
});

afterEach(() => {
	vi.unstubAllGlobals();
	mockedUseSpeechRecognition.mockReset();
	vi.restoreAllMocks();
});

describe("AgentChatInput", () => {
	it("fills its container when the page column sets the width", () => {
		localStorage.removeItem("agents.chat-full-width");
		const { rerender } = renderInput(<AgentChatInput {...inputProps} />);
		const column = screen.getByTestId("chat-composer").parentElement;

		expect(column).toHaveClass("max-w-3xl");

		rerender(
			<AppProviders>
				<AgentChatInput {...inputProps} fillWidth />
			</AppProviders>,
		);

		expect(screen.getByTestId("chat-composer").parentElement).toHaveClass(
			"max-w-full",
		);
	});

	it("focuses the editor each time the highlight key changes", async () => {
		const { rerender } = renderInput(<AgentChatInput {...inputProps} />);
		const editor = screen.getByRole("textbox", { name: "Chat message" });

		for (const highlightKey of ["first-click", "second-click"]) {
			act(() => editor.blur());
			rerender(
				<AppProviders>
					<AgentChatInput {...inputProps} highlightKey={highlightKey} />
				</AppProviders>,
			);
			await waitFor(() => expect(editor).toHaveFocus());
		}
	});

	it("accepts drafts without sending while submission is disabled", async () => {
		const user = userEvent.setup();
		const inputRef = createRef<ChatMessageInputRef>();
		const onSend = vi.fn();

		renderInput(
			<AgentChatInput
				onSend={onSend}
				inputRef={inputRef}
				isDisabled
				isLoading={false}
				selectedModel={modelOptions[0].id}
				onModelChange={vi.fn()}
				modelOptions={modelOptions}
				modelSelectorPlaceholder="Select model"
				hasModelOptions
				canConfigureAgentSetup={false}
				initialValue=""
				onContentChange={vi.fn()}
				planModeEnabled={false}
				onPlanModeToggle={vi.fn()}
				isModelCatalogLoading={false}
			/>,
		);

		await user.click(screen.getByRole("textbox", { name: "Chat message" }));
		await user.paste("Draft while models load");
		await waitFor(() => {
			expect(inputRef.current?.getValue()).toBe("Draft while models load");
		});
		await user.keyboard("{Enter}");
		expect(onSend).not.toHaveBeenCalled();
	});

	it("offers the chat organization's skills in the slash menu", async () => {
		const user = userEvent.setup();
		const inputRef = createRef<ChatMessageInputRef>();
		const queryClient = createTestQueryClient();
		queryClient.setQueryData(userSkills().queryKey, []);
		queryClient.setQueryData(organizationSkills("org-1").queryKey, [
			{ ...MockSkill, name: "release-notes" },
		]);
		queryClient.setQueryData(
			organizationSkillPreferencesKey("org-1"),
			MockOrganizationSkillPreferences,
		);

		render(
			<AppProviders queryClient={queryClient}>
				<AgentChatInput
					{...inputProps}
					inputRef={inputRef}
					chatOrganizationId="org-1"
				/>
			</AppProviders>,
			{ wrapper: MemoryRouter },
		);

		await user.click(screen.getByRole("textbox", { name: "Chat message" }));
		await user.paste("/rel");
		await user.click(
			await screen.findByRole("option", { name: /release-notes/ }),
		);
		expect(inputRef.current?.getContentParts()).toContainEqual({
			type: "skill-invocation",
			source: "org",
			name: "release-notes",
		});
	});

	it("sends a message that holds only a skill chip", async () => {
		const user = userEvent.setup();
		const inputRef = createRef<ChatMessageInputRef>();
		const onSend = vi.fn();
		renderInput(
			<AgentChatInput {...inputProps} onSend={onSend} inputRef={inputRef} />,
		);
		await waitFor(() => expect(inputRef.current).not.toBeNull());

		act(() => inputRef.current?.insertSkill("project", "triage"));
		await user.click(screen.getByRole("button", { name: "Send" }));
		expect(onSend).toHaveBeenCalledTimes(1);
	});

	it("offers the chat project's skills in the slash menu", async () => {
		const user = userEvent.setup();
		const inputRef = createRef<ChatMessageInputRef>();
		vi.spyOn(API.experimental, "getUserSkills").mockResolvedValue([]);
		vi.spyOn(API.experimental, "getOrganizationSkills").mockResolvedValue([]);
		vi.spyOn(
			API.experimental,
			"getOrganizationSkillPreferences",
		).mockResolvedValue(MockOrganizationSkillPreferences);
		const getChatProjectSkills = vi
			.spyOn(API.experimental, "getChatProjectSkills")
			.mockResolvedValue([{ ...MockSkill, name: "project-conventions" }]);
		vi.spyOn(API.experimental, "getChatProjects").mockResolvedValue([
			{ ...MockChatProject, id: "project-1" },
		]);

		render(
			<AppProviders queryClient={createTestQueryClient()}>
				<AgentChatInput
					{...inputProps}
					inputRef={inputRef}
					chatOrganizationId="org-1"
					chatProjectId="project-1"
				/>
			</AppProviders>,
			{ wrapper: MemoryRouter },
		);

		await user.click(screen.getByRole("textbox", { name: "Chat message" }));
		await user.paste("/proj");
		await user.click(
			await screen.findByRole("option", { name: /project-conventions/ }),
		);
		expect(inputRef.current?.getContentParts()).toContainEqual({
			type: "skill-invocation",
			source: "project",
			name: "project-conventions",
		});
		expect(getChatProjectSkills).toHaveBeenCalledWith("org-1", "project-1");
	});

	it("accepts typing without sending while a send is pending", async () => {
		const user = userEvent.setup();
		const inputRef = createRef<ChatMessageInputRef>();
		const onSend = vi.fn();

		renderInput(
			<AgentChatInput
				onSend={onSend}
				inputRef={inputRef}
				isDisabled={false}
				isLoading
				selectedModel={modelOptions[0].id}
				onModelChange={vi.fn()}
				modelOptions={modelOptions}
				modelSelectorPlaceholder="Select model"
				hasModelOptions
				canConfigureAgentSetup={false}
				initialValue=""
				onContentChange={vi.fn()}
				planModeEnabled={false}
				onPlanModeToggle={vi.fn()}
				isModelCatalogLoading={false}
			/>,
		);

		await user.click(screen.getByRole("textbox", { name: "Chat message" }));
		await user.paste("Next message");
		await waitFor(() => {
			expect(inputRef.current?.getValue()).toBe("Next message");
		});
		await user.keyboard("{Enter}");
		expect(onSend).not.toHaveBeenCalled();
	});

	it.each([
		["a pending send settles", { isLoading: true }],
		["the composer is enabled", { isDisabled: true }],
	])("loads project actions only once %s", async (_, blocked) => {
		const getChatProjectSkills = vi
			.spyOn(API.experimental, "getChatProjectSkills")
			.mockResolvedValue([]);
		const queryClient = createTestQueryClient();
		const renderInput = (isBlocked: boolean) => (
			<AppProviders queryClient={queryClient}>
				<AgentChatInput
					{...inputProps}
					{...(isBlocked ? blocked : {})}
					chatOrganizationId="org-1"
					chatProjectId="project-1"
					showProjectActions
				/>
			</AppProviders>
		);

		const { rerender } = render(renderInput(true), { wrapper: MemoryRouter });
		await screen.findByRole("textbox", { name: "Chat message" });
		expect(getChatProjectSkills).not.toHaveBeenCalled();

		rerender(renderInput(false));
		await waitFor(() =>
			expect(getChatProjectSkills).toHaveBeenCalledWith("org-1", "project-1"),
		);
	});

	it.each([
		{ lockWhileLoading: false, focused: "Elsewhere" },
		{ lockWhileLoading: true, focused: "Chat message" },
	])(
		"focuses $focused when a send completes with lockWhileLoading $lockWhileLoading",
		async ({ lockWhileLoading, focused }) => {
			const user = userEvent.setup();
			const input = (isLoading: boolean) => (
				<AppProviders>
					<button type="button">Elsewhere</button>
					<AgentChatInput
						onSend={vi.fn()}
						isDisabled={false}
						isLoading={isLoading}
						lockWhileLoading={lockWhileLoading}
						selectedModel={modelOptions[0].id}
						onModelChange={vi.fn()}
						modelOptions={modelOptions}
						modelSelectorPlaceholder="Select model"
						hasModelOptions
						canConfigureAgentSetup={false}
						initialValue=""
						onContentChange={vi.fn()}
						planModeEnabled={false}
						onPlanModeToggle={vi.fn()}
						isModelCatalogLoading={false}
					/>
				</AppProviders>
			);
			const { rerender } = render(input(true), { wrapper: MemoryRouter });

			const elsewhere = screen.getByRole("button", { name: "Elsewhere" });
			await user.click(elsewhere);
			rerender(input(false));
			// Lexical moves DOM focus in its update commit, after this render.
			await act(async () => {});

			expect(
				screen.getByRole(focused === "Elsewhere" ? "button" : "textbox", {
					name: focused,
				}),
			).toHaveFocus();
		},
	);

	it("attaches supported dropped files and reports unsupported ones", () => {
		const onAttach = vi.fn();
		const toastError = vi.spyOn(toast, "error");

		renderInput(
			<AgentChatInput
				onSend={vi.fn()}
				onAttach={onAttach}
				attachments={[]}
				isDisabled={false}
				isLoading={false}
				selectedModel={modelOptions[0].id}
				onModelChange={vi.fn()}
				modelOptions={modelOptions}
				modelSelectorPlaceholder="Select model"
				hasModelOptions
				canConfigureAgentSetup={false}
				initialValue=""
				onContentChange={vi.fn()}
				planModeEnabled={false}
				onPlanModeToggle={vi.fn()}
				isModelCatalogLoading={false}
			/>,
		);

		const svg = createMockFile("diagram.svg", "image/svg+xml");
		const zip = createMockFile("archive.zip", "application/zip");
		fireEvent.drop(screen.getByRole("textbox", { name: "Chat message" }), {
			dataTransfer: { files: [svg, zip] },
		});

		expect(onAttach).toHaveBeenCalledWith([svg]);
		expect(toastError).toHaveBeenCalledWith(
			"Unsupported file type: archive.zip",
		);
	});

	it("cycles through draft previews and focuses the last viewed thumbnail", async () => {
		const user = userEvent.setup();
		const image = createMockFile("photo.png", "image/png");
		const text = createMockFile("notes.txt", "text/plain");
		renderInput(
			<AgentChatInput
				{...inputProps}
				attachments={[image, text]}
				onRemoveAttachment={vi.fn()}
				previewUrls={new Map([[image, "blob:photo"]])}
				textContents={new Map([[text, "Notes"]])}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "photo.png" }));
		await user.keyboard("{ArrowRight}");
		await screen.findByRole("dialog", { name: "notes.txt" });
		await user.keyboard("{Escape}");

		await waitFor(() =>
			expect(
				screen.getByRole("button", { name: "View notes.txt" }),
			).toHaveFocus(),
		);
	});

	it.each([404, 503])(
		"keeps the draft preview open after a %i and skips only expired files",
		async (status) => {
			const user = userEvent.setup();
			const image = createMockFile("photo.png", "image/png");
			const text = createMockFile("notes.txt", "text/plain");
			const last = createMockFile("last.txt", "text/plain");
			const toastError = vi.spyOn(toast, "error");
			server.use(
				http.get(
					"/api/v2/chats/files/notes",
					() => new HttpResponse(null, { status }),
					{ once: true },
				),
				http.get("/api/v2/chats/files/notes", () => HttpResponse.text("Notes")),
			);
			renderInput(
				<AgentChatInput
					{...inputProps}
					attachments={[image, text, last]}
					onRemoveAttachment={vi.fn()}
					previewUrls={new Map([[image, "blob:photo"]])}
					uploadStates={
						new Map([[text, { status: "uploaded", fileId: "notes" }]])
					}
					textContents={new Map([[last, "Last"]])}
				/>,
			);
			await user.click(screen.getByRole("button", { name: "photo.png" }));
			const dialog = screen.getByRole("dialog");
			await user.keyboard("{ArrowRight}");
			await waitFor(() => expect(toastError).toHaveBeenCalled());
			expect(dialog).toBeInTheDocument();
			await user.keyboard("{ArrowRight}");
			await screen.findByRole("dialog", {
				name: status === 404 ? "last.txt" : "notes.txt",
			});
		},
	);

	it("turns a server off from the group pill's menu", async () => {
		const user = userEvent.setup();
		const onMCPSelectionChange = vi.fn();
		renderInput(
			<AgentChatInput
				{...inputProps}
				mcpServers={mockMCPServers}
				selectedMCPServerIds={mockSelectedMCPServerIds}
				onMCPSelectionChange={onMCPSelectionChange}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "3 MCPs" }));
		await user.click(
			within(screen.getByRole("dialog")).getByRole("switch", {
				name: "Disable Linear",
			}),
		);
		expect(onMCPSelectionChange).toHaveBeenCalledWith([
			mockSentryMCP.id,
			mockGitHubMCP.id,
		]);
	});

	it("keeps keyboard focus in the menu through the below-md submenus", async () => {
		const user = userEvent.setup();
		stubViewport(true, belowMdViewportMediaQuery);
		renderInput(
			<AgentChatInput
				{...inputProps}
				mcpServers={mockMCPServers}
				selectedMCPServerIds={mockSelectedMCPServerIds}
				onMCPSelectionChange={vi.fn()}
				workspaceOptions={[MockWorkspace]}
				onWorkspaceChange={vi.fn()}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "More options" }));
		(await screen.findByRole("button", { name: /MCP servers/ })).focus();
		await user.keyboard("{Enter}");
		expect(await screen.findByRole("button", { name: "Back" })).toHaveFocus();
		await user.keyboard("{Enter}");
		expect(screen.getByRole("button", { name: /MCP servers/ })).toHaveFocus();

		screen.getByRole("button", { name: "Attach workspace" }).focus();
		await user.keyboard("{Enter}");
		expect(await screen.findByRole("button", { name: "Back" })).toHaveFocus();
		await user.keyboard("{Enter}");
		expect(
			screen.getByRole("button", { name: "Attach workspace" }),
		).toHaveFocus();
	});

	it("marks only the attached workspace as current in the workspace picker", async () => {
		const user = userEvent.setup();
		stubViewport(true, belowMdViewportMediaQuery);
		const mockOtherWorkspace = {
			...MockWorkspace,
			id: "other-workspace-id",
			name: "other-workspace",
		};
		renderInput(
			<AgentChatInput
				{...inputProps}
				workspaceOptions={[MockWorkspace, mockOtherWorkspace]}
				selectedWorkspaceId={mockOtherWorkspace.id}
				onWorkspaceChange={vi.fn()}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "More options" }));
		await user.click(
			await screen.findByRole("button", { name: "Attach workspace" }),
		);

		const chosen = await screen.findByRole("option", {
			name: mockOtherWorkspace.name,
		});
		expect(chosen).toHaveAttribute("aria-selected", "true");
		expect(chosen).toHaveAttribute("aria-current", "true");
		const other = screen.getByRole("option", { name: MockWorkspace.name });
		expect(other).toHaveAttribute("aria-selected", "false");
		expect(other).toHaveAttribute("aria-current", "false");
	});

	it("enables an unselected MCP server from the MCP servers submenu", async () => {
		const user = userEvent.setup();
		const onMCPSelectionChange = vi.fn();
		renderInput(
			<AgentChatInput
				{...inputProps}
				mcpServers={[...mockMCPServers, mockNotionMCP]}
				selectedMCPServerIds={mockSelectedMCPServerIds}
				onMCPSelectionChange={onMCPSelectionChange}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "More options" }));
		await user.click(
			await screen.findByRole("button", { name: /MCP servers/ }),
		);
		await user.click(
			await screen.findByRole("switch", { name: "Enable Notion" }),
		);
		expect(onMCPSelectionChange).toHaveBeenCalledWith([
			mockSentryMCP.id,
			mockLinearMCP.id,
			mockGitHubMCP.id,
			mockNotionMCP.id,
		]);
	});

	it("announces a disconnected always-on server as always on", async () => {
		const user = userEvent.setup();
		const mockDisconnectedSentryMCP = {
			...mockSentryMCP,
			auth_connected: false,
		};
		renderInput(
			<AgentChatInput
				{...inputProps}
				mcpServers={[mockDisconnectedSentryMCP, mockLinearMCP]}
				selectedMCPServerIds={[mockDisconnectedSentryMCP.id, mockLinearMCP.id]}
				onMCPSelectionChange={vi.fn()}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "More options" }));
		await user.click(
			await screen.findByRole("button", { name: /MCP servers/ }),
		);
		const menu = await screen.findByRole("group", { name: "MCP servers" });
		expect(menu).toHaveTextContent(/Sentry\s*Always on/);
		expect(
			within(menu).getByRole("img", { name: "Not connected" }),
		).toBeInTheDocument();
	});

	it("turns a server on from the empty MCP pill", async () => {
		const user = userEvent.setup();
		const onMCPSelectionChange = vi.fn();
		renderInput(
			<AgentChatInput
				{...inputProps}
				mcpServers={[mockLinearMCP, mockGitHubMCP]}
				selectedMCPServerIds={[]}
				onMCPSelectionChange={onMCPSelectionChange}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Add MCPs" }));
		await user.click(
			within(screen.getByRole("dialog")).getByRole("switch", {
				name: "Enable Linear",
			}),
		);
		expect(onMCPSelectionChange).toHaveBeenCalledWith([mockLinearMCP.id]);
	});

	it("excludes selected MCP servers that still need OAuth from the pill count", () => {
		renderInput(
			<AgentChatInput
				{...inputProps}
				mcpServers={[mockSentryMCP, mockLinearMCP, mockGitHubMCPNeedingAuth]}
				selectedMCPServerIds={[
					mockSentryMCP.id,
					mockLinearMCP.id,
					mockGitHubMCPNeedingAuth.id,
				]}
				onMCPSelectionChange={vi.fn()}
			/>,
		);

		expect(screen.getByRole("button", { name: "2 MCPs" })).toBeInTheDocument();
	});

	it("allows viewing a disabled MCP group without changing its selection", async () => {
		const user = userEvent.setup();
		const onMCPSelectionChange = vi.fn();
		renderInput(
			<AgentChatInput
				{...inputProps}
				isDisabled
				mcpServers={mockMCPServers}
				selectedMCPServerIds={mockSelectedMCPServerIds}
				onMCPSelectionChange={onMCPSelectionChange}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "3 MCPs" }));
		await user.click(
			within(screen.getByRole("dialog")).getByRole("switch", {
				name: "Disable Linear",
			}),
		);
		expect(onMCPSelectionChange).not.toHaveBeenCalled();
	});

	it("opens MCP connections settings with a way back to the chat", async () => {
		const user = userEvent.setup();
		const onSettingsState = vi.fn();
		const SettingsPage = () => {
			onSettingsState(useLocation().state);
			return null;
		};
		renderWithRouter(
			createMemoryRouter(
				[
					{
						path: "/agents/:chatId",
						element: (
							<AgentChatInput
								{...inputProps}
								chatOrganizationId="org-1"
								mcpServers={[mockLinearMCP]}
								selectedMCPServerIds={[]}
								onMCPSelectionChange={vi.fn()}
							/>
						),
					},
					{
						path: "/agents/settings/mcp-connections",
						element: <SettingsPage />,
					},
				],
				{ initialEntries: ["/agents/chat-1?tab=git"] },
			),
		);

		await user.click(screen.getByRole("button", { name: "More options" }));
		await user.click(
			await screen.findByRole("button", { name: /MCP servers/ }),
		);
		await user.click(
			await screen.findByRole("button", { name: "Manage MCP connections" }),
		);
		await waitFor(() =>
			expect(onSettingsState).toHaveBeenCalledWith({
				from: "/agents/chat-1?tab=git",
				organizationId: "org-1",
			}),
		);
	});

	const renderWithEnterSendPreference = (children: React.ReactNode) => {
		vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
			MockUserPreferenceSettings,
		);
		const queryClient = createTestQueryClient();
		queryClient.setQueryData(preferenceSettingsKey, MockUserPreferenceSettings);
		return render(
			<AppProviders queryClient={queryClient}>{children}</AppProviders>,
			{ wrapper: MemoryRouter },
		);
	};

	it.each<{
		name: string;
		props: Partial<React.ComponentProps<typeof AgentChatInput>>;
		busyBehavior: TypesGen.ChatBusyBehavior | undefined;
	}>([
		{
			name: "Cmd/Ctrl+Enter sends the draft for after the turn",
			props: {},
			busyBehavior: "queue",
		},
		{
			name: "the After turn shortcut saves an edit without a busy behavior",
			props: { editingKind: "queued" },
			busyBehavior: undefined,
		},
	])("on a busy chat, $name", async ({ props, busyBehavior }) => {
		const user = userEvent.setup();
		const onSend = vi.fn();

		renderWithEnterSendPreference(
			<AgentChatInput
				{...inputProps}
				onSend={onSend}
				isStreaming
				onInterrupt={vi.fn()}
				{...props}
			/>,
		);

		await user.click(screen.getByRole("textbox", { name: "Chat message" }));
		await user.paste("Run the tests after this");
		await user.keyboard("{Control>}{Enter}{/Control}");
		expect(onSend).toHaveBeenCalledWith(
			"Run the tests after this",
			busyBehavior,
		);
	});

	it("on a busy chat, the After turn shortcut sends nothing from an empty composer", async () => {
		const user = userEvent.setup();
		const onSend = vi.fn();
		const onPromoteQueuedMessage = vi.fn();

		renderWithEnterSendPreference(
			<AgentChatInput
				{...inputProps}
				onSend={onSend}
				isStreaming
				onInterrupt={vi.fn()}
				queuedMessages={[MockChatQueuedMessage]}
				onPromoteQueuedMessage={onPromoteQueuedMessage}
			/>,
		);

		await user.click(screen.getByRole("textbox", { name: "Chat message" }));
		await user.keyboard("{Control>}{Enter}{/Control}");
		expect(onSend).not.toHaveBeenCalled();
		expect(onPromoteQueuedMessage).not.toHaveBeenCalled();
	});

	it("on a busy chat, a right-click on Send opens a menu that sends after the turn", async () => {
		const user = userEvent.setup();
		const onSend = vi.fn();

		renderInput(
			<AgentChatInput
				{...inputProps}
				onSend={onSend}
				isStreaming
				onInterrupt={vi.fn()}
				initialValue="Run the tests after this"
			/>,
		);

		await user.pointer({
			keys: "[MouseRight]",
			target: await screen.findByRole("button", { name: "Send during turn" }),
		});
		await user.click(
			await screen.findByRole("menuitem", { name: "Send after turn" }),
		);
		expect(onSend).toHaveBeenCalledWith("Run the tests after this", "queue");
	});

	it("on a busy chat, Escape closes the send menu and returns focus to Send", async () => {
		const user = userEvent.setup();

		renderInput(
			<AgentChatInput
				{...inputProps}
				isStreaming
				onInterrupt={vi.fn()}
				initialValue="Run the tests after this"
			/>,
		);

		const sendButton = await screen.findByRole("button", {
			name: "Send during turn",
		});
		await user.pointer({ keys: "[MouseRight]", target: sendButton });
		await screen.findByRole("menu");
		await user.keyboard("{Escape}");
		await waitFor(() => expect(sendButton).toHaveFocus());
	});

	it("on a busy chat, a long press on Send opens the menu and the release does not send", async () => {
		const user = userEvent.setup();
		const onSend = vi.fn();

		renderInput(
			<AgentChatInput
				{...inputProps}
				onSend={onSend}
				isStreaming
				onInterrupt={vi.fn()}
				initialValue="Run the tests after this"
			/>,
		);

		const sendButton = await screen.findByRole("button", {
			name: "Send during turn",
		});
		await user.pointer({ keys: "[TouchA>]", target: sendButton });
		const sendItem = await screen.findByRole("menuitem", {
			name: "Send during turn",
		});
		await user.pointer({ keys: "[/TouchA]", target: sendButton });
		expect(onSend).not.toHaveBeenCalled();

		await user.click(sendItem);
		expect(onSend).toHaveBeenCalledWith("Run the tests after this", undefined);
	});

	it("closes the send menu when the turn ends, so Send sends again", async () => {
		const user = userEvent.setup();
		const onSend = vi.fn();
		const queryClient = createTestQueryClient();
		const input = (isStreaming: boolean) => (
			<AppProviders queryClient={queryClient}>
				<AgentChatInput
					{...inputProps}
					onSend={onSend}
					isStreaming={isStreaming}
					onInterrupt={vi.fn()}
					initialValue="Run the tests after this"
				/>
			</AppProviders>
		);
		const { rerender } = render(input(true), { wrapper: MemoryRouter });

		await user.pointer({
			keys: "[MouseRight]",
			target: await screen.findByRole("button", { name: "Send during turn" }),
		});
		await screen.findByRole("menu");

		rerender(input(false));
		await user.click(screen.getByRole("button", { name: "Send" }));
		expect(onSend).toHaveBeenCalledWith("Run the tests after this", undefined);
	});

	it("on an idle chat, a right-click on Send keeps the browser menu", async () => {
		renderInput(
			<AgentChatInput {...inputProps} initialValue="Run the tests" />,
		);

		expect(
			fireEvent.contextMenu(
				await screen.findByRole("button", { name: "Send" }),
			),
		).toBe(true);
	});

	it("swaps Stop for the Send button once a draft is entered while streaming", async () => {
		const user = userEvent.setup();
		const inputRef = createRef<ChatMessageInputRef>();
		const onSend = vi.fn();
		const onInterrupt = vi.fn();

		renderInput(
			<AgentChatInput
				onSend={onSend}
				inputRef={inputRef}
				isDisabled={false}
				isLoading={false}
				isStreaming
				onInterrupt={onInterrupt}
				selectedModel={modelOptions[0].id}
				onModelChange={vi.fn()}
				modelOptions={modelOptions}
				modelSelectorPlaceholder="Select model"
				hasModelOptions
				canConfigureAgentSetup={false}
				initialValue=""
				onContentChange={vi.fn()}
				planModeEnabled={false}
				onPlanModeToggle={vi.fn()}
				isModelCatalogLoading={false}
			/>,
		);

		expect(
			screen.queryByRole("button", { name: "Send during turn" }),
		).toBeNull();
		await user.click(screen.getByRole("button", { name: "Stop" }));
		expect(onInterrupt).toHaveBeenCalledTimes(1);
		expect(onSend).not.toHaveBeenCalled();

		await user.click(screen.getByRole("textbox", { name: "Chat message" }));
		await user.paste("Also update the docs");
		await waitFor(() => {
			expect(inputRef.current?.getValue()).toBe("Also update the docs");
		});

		expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
		await user.click(screen.getByRole("button", { name: "Send during turn" }));
		expect(onSend).toHaveBeenCalledWith("Also update the docs", undefined);
		expect(onInterrupt).toHaveBeenCalledTimes(1);

		inputRef.current?.clear();
		await waitFor(() => {
			expect(inputRef.current?.getValue()).toBe("");
		});

		expect(
			screen.queryByRole("button", { name: "Send during turn" }),
		).toBeNull();
		await user.click(screen.getByRole("button", { name: "Stop" }));
		expect(onInterrupt).toHaveBeenCalledTimes(2);
	});

	it.each([
		["history", "Stop", "onInterrupt"],
		["queued", "Save edit", "onSend"],
	] as const)(
		"a %s edit while streaming puts %s in the footer slot",
		async (editingKind, buttonName, calledHandler) => {
			const user = userEvent.setup();
			const handlers = { onSend: vi.fn(), onInterrupt: vi.fn() };

			renderInput(
				<AgentChatInput
					{...handlers}
					isDisabled={false}
					isLoading={false}
					isStreaming
					editingKind={editingKind}
					initialValue="Edited text"
					selectedModel={modelOptions[0].id}
					onModelChange={vi.fn()}
					modelOptions={modelOptions}
					modelSelectorPlaceholder="Select model"
					hasModelOptions
					canConfigureAgentSetup={false}
					onContentChange={vi.fn()}
					planModeEnabled={false}
					onPlanModeToggle={vi.fn()}
					isModelCatalogLoading={false}
				/>,
			);

			await user.click(await screen.findByRole("button", { name: buttonName }));
			expect(handlers[calledHandler]).toHaveBeenCalledTimes(1);
		},
	);

	it("shows a disabled Send button without a spinner while an interrupt is pending", async () => {
		const user = userEvent.setup();
		const onSend = vi.fn();

		renderInput(
			<AgentChatInput
				onSend={onSend}
				isDisabled={false}
				isLoading
				isStreaming
				isInterruptPending
				onInterrupt={vi.fn()}
				initialValue="Also update the docs"
				selectedModel={modelOptions[0].id}
				onModelChange={vi.fn()}
				modelOptions={modelOptions}
				modelSelectorPlaceholder="Select model"
				hasModelOptions
				canConfigureAgentSetup={false}
				onContentChange={vi.fn()}
				planModeEnabled={false}
				onPlanModeToggle={vi.fn()}
				isModelCatalogLoading={false}
			/>,
		);

		const sendButton = screen.getByRole("button", { name: "Send during turn" });
		expect(sendButton).toBeDisabled();
		expect(within(sendButton).queryByTitle("Loading spinner")).toBeNull();
		await user.click(sendButton);
		expect(onSend).not.toHaveBeenCalled();
	});

	it("advertises the Enter send shortcut only on desktop viewports", () => {
		const props = {
			onSend: vi.fn(),
			isDisabled: false,
			isLoading: false,
			isStreaming: true,
			onInterrupt: vi.fn(),
			initialValue: "Also update the docs",
			selectedModel: modelOptions[0].id,
			onModelChange: vi.fn(),
			modelOptions,
			modelSelectorPlaceholder: "Select model",
			hasModelOptions: true,
			canConfigureAgentSetup: false,
			onContentChange: vi.fn(),
			planModeEnabled: false,
			onPlanModeToggle: vi.fn(),
			isModelCatalogLoading: false,
		};

		stubViewport(false);
		const desktop = renderInput(<AgentChatInput {...props} />);
		expect(
			screen
				.getByRole("button", { name: "Send during turn" })
				.getAttribute("aria-keyshortcuts"),
		).toMatch(/Enter/);
		desktop.unmount();

		stubViewport(true);
		renderInput(<AgentChatInput {...props} />);
		expect(
			screen.getByRole("button", { name: "Send during turn" }),
		).not.toHaveAttribute("aria-keyshortcuts");
	});

	it("keeps Accept and Cancel available while a recording outlives the start of a turn", async () => {
		const user = userEvent.setup();
		const stop = vi.fn();
		const cancel = vi.fn();
		mockedUseSpeechRecognition.mockReturnValue({
			isSupported: true,
			isRecording: true,
			transcript: "",
			error: null,
			start: vi.fn(),
			stop,
			cancel,
		});

		renderInput(
			<AgentChatInput
				onSend={vi.fn()}
				isDisabled={false}
				isLoading={false}
				isStreaming
				onInterrupt={vi.fn()}
				selectedModel={modelOptions[0].id}
				onModelChange={vi.fn()}
				modelOptions={modelOptions}
				modelSelectorPlaceholder="Select model"
				hasModelOptions
				canConfigureAgentSetup={false}
				initialValue=""
				onContentChange={vi.fn()}
				planModeEnabled={false}
				onPlanModeToggle={vi.fn()}
				isModelCatalogLoading={false}
			/>,
		);

		expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
		await user.click(
			screen.getByRole("button", { name: "Accept voice input" }),
		);
		expect(stop).toHaveBeenCalledTimes(1);
		await user.click(
			screen.getByRole("button", { name: "Cancel voice input" }),
		);
		expect(cancel).toHaveBeenCalledTimes(1);
	});

	it("lets Escape on a chip's remove button cancel a history edit", async () => {
		const user = userEvent.setup();
		const inputRef = createRef<ChatMessageInputRef>();
		const onCancelEdit = vi.fn();
		renderInput(
			<AgentChatInput
				{...inputProps}
				inputRef={inputRef}
				editingKind="history"
				onCancelEdit={onCancelEdit}
			/>,
		);
		await waitFor(() => expect(inputRef.current).not.toBeNull());
		act(() => inputRef.current?.insertSkill("project", "triage"));
		const remove = await screen.findByRole("button", {
			name: "Remove skill /project/triage",
		});
		act(() => remove.focus());

		await user.keyboard("{Escape}");
		expect(onCancelEdit).toHaveBeenCalledTimes(1);
	});

	it.each([
		["cancel an edit", "onCancelEdit", { editingKind: "history" }],
		["interrupt a streaming turn", "onInterrupt", { isStreaming: true }],
	] as const)(
		"lets Escape that closes a composer popover not %s",
		async (_, callbackName, props) => {
			const user = userEvent.setup();
			const callback = vi.fn();
			renderInput(
				<AgentChatInput
					{...inputProps}
					{...props}
					{...{ [callbackName]: callback }}
					mcpServers={mockMCPServers}
					selectedMCPServerIds={mockSelectedMCPServerIds}
					onMCPSelectionChange={vi.fn()}
				/>,
			);

			await user.click(screen.getByRole("button", { name: "3 MCPs" }));
			await screen.findByRole("dialog");
			await user.keyboard("{Escape}");
			await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
			expect(callback).not.toHaveBeenCalled();

			await user.click(screen.getByRole("textbox", { name: "Chat message" }));
			await user.keyboard("{Escape}");
			expect(callback).toHaveBeenCalledTimes(1);
		},
	);

	it("names the cancel button of a queued edit on a paused chat for the send that follows", async () => {
		const user = userEvent.setup();
		const onCancelEdit = vi.fn();
		renderInput(
			<AgentChatInput
				{...inputProps}
				editingKind="queued"
				isChatPaused
				onCancelEdit={onCancelEdit}
			/>,
		);

		await user.click(
			screen.getByRole("button", { name: "Cancel edit and send unchanged" }),
		);
		expect(onCancelEdit).toHaveBeenCalledTimes(1);
	});

	it("keeps skill chips through a voice recording and its cancellation", async () => {
		const user = userEvent.setup();
		const inputRef = createRef<ChatMessageInputRef>();
		const speech = { isRecording: false, transcript: "" };
		mockedUseSpeechRecognition.mockImplementation(() => ({
			isSupported: true,
			error: null,
			...speech,
			start: vi.fn(),
			stop: vi.fn(),
			cancel: vi.fn(),
		}));
		const input = () => (
			<AppProviders>
				<AgentChatInput {...inputProps} inputRef={inputRef} />
			</AppProviders>
		);
		const { rerender } = render(input(), { wrapper: MemoryRouter });
		await waitFor(() => expect(inputRef.current).not.toBeNull());
		act(() => inputRef.current?.insertSkill("project", "triage"));
		const chip = {
			type: "skill-invocation",
			source: "project",
			name: "triage",
		};

		await user.click(screen.getByRole("button", { name: "Voice input" }));
		Object.assign(speech, { isRecording: true, transcript: "check this" });
		rerender(input());
		await waitFor(() =>
			expect(inputRef.current?.getContentParts()).toEqual([
				chip,
				{ type: "text", text: " check this" },
			]),
		);
		await user.click(
			screen.getByRole("button", { name: "Cancel voice input" }),
		);
		Object.assign(speech, { isRecording: false, transcript: "" });
		rerender(input());

		await waitFor(() =>
			expect(inputRef.current?.getContentParts()).toEqual([
				chip,
				{ type: "text", text: " " },
			]),
		);
	});

	it("lets a recording start while a turn is streaming", async () => {
		const user = userEvent.setup();
		const start = vi.fn();
		mockedUseSpeechRecognition.mockReturnValue({
			isSupported: true,
			isRecording: false,
			transcript: "",
			error: null,
			start,
			stop: vi.fn(),
			cancel: vi.fn(),
		});

		renderInput(
			<AgentChatInput
				onSend={vi.fn()}
				isDisabled={false}
				isLoading={false}
				isStreaming
				onInterrupt={vi.fn()}
				selectedModel={modelOptions[0].id}
				onModelChange={vi.fn()}
				modelOptions={modelOptions}
				modelSelectorPlaceholder="Select model"
				hasModelOptions
				canConfigureAgentSetup={false}
				initialValue=""
				onContentChange={vi.fn()}
				planModeEnabled={false}
				onPlanModeToggle={vi.fn()}
				isModelCatalogLoading={false}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Voice input" }));
		expect(start).toHaveBeenCalledTimes(1);
		expect(screen.getByRole("button", { name: "Stop" })).toBeEnabled();
	});

	it("falls back to pasted text when every pasted file is refused", async () => {
		const onAttach = vi.fn();
		const inputRef = createRef<ChatMessageInputRef>();

		renderInput(
			<AgentChatInput
				inputRef={inputRef}
				onSend={vi.fn()}
				onAttach={onAttach}
				attachments={[]}
				isDisabled={false}
				isLoading={false}
				selectedModel={modelOptions[0].id}
				onModelChange={vi.fn()}
				modelOptions={modelOptions}
				modelSelectorPlaceholder="Select model"
				hasModelOptions
				canConfigureAgentSetup={false}
				initialValue=""
				onContentChange={vi.fn()}
				planModeEnabled={false}
				onPlanModeToggle={vi.fn()}
				isModelCatalogLoading={false}
			/>,
		);

		const target = screen.getByRole("textbox", { name: "Chat message" });
		target.focus();
		// Clipboard carrying both a file and a text payload. Without
		// workspaceUploads the zip cannot be routed anywhere, so the
		// paste must fall back to inserting the clipboard text.
		fireEvent.paste(target, {
			clipboardData: {
				files: [createMockFile("dataset.zip", "application/zip")],
				types: ["Files", "text/plain"],
				getData: (type: string) =>
					type === "text/plain" ? "notes about the archive" : "",
			},
		});

		await waitFor(() => {
			expect(inputRef.current?.getValue()).toContain("notes about the archive");
		});
		expect(onAttach).not.toHaveBeenCalled();
	});

	it("routes workspace files to workspace uploads instead of attachments", () => {
		const onAttach = vi.fn();
		const onWorkspaceAttach = vi.fn();

		renderInput(
			<AgentChatInput
				onSend={vi.fn()}
				onAttach={onAttach}
				attachments={[]}
				workspaceUploads={{
					uploads: [],
					onAttach: onWorkspaceAttach,
					onRemove: vi.fn(),
				}}
				isDisabled={false}
				isLoading={false}
				selectedModel={modelOptions[0].id}
				onModelChange={vi.fn()}
				modelOptions={modelOptions}
				modelSelectorPlaceholder="Select model"
				hasModelOptions
				canConfigureAgentSetup={false}
				initialValue=""
				onContentChange={vi.fn()}
				planModeEnabled={false}
				onPlanModeToggle={vi.fn()}
				isModelCatalogLoading={false}
			/>,
		);

		const zip = createMockFile("dataset.zip", "application/zip");
		fireEvent.drop(screen.getByRole("textbox", { name: "Chat message" }), {
			dataTransfer: { files: [zip] },
		});

		expect(onWorkspaceAttach).toHaveBeenCalledWith([zip]);
		expect(onAttach).not.toHaveBeenCalled();
	});

	it("refuses workspace files while the composer is disabled", () => {
		const onAttach = vi.fn();
		const onWorkspaceAttach = vi.fn();
		const toastError = vi.spyOn(toast, "error");

		renderInput(
			<AgentChatInput
				onSend={vi.fn()}
				onAttach={onAttach}
				attachments={[]}
				workspaceUploads={{
					uploads: [],
					onAttach: onWorkspaceAttach,
					onRemove: vi.fn(),
				}}
				isDisabled
				isLoading={false}
				selectedModel={modelOptions[0].id}
				onModelChange={vi.fn()}
				modelOptions={modelOptions}
				modelSelectorPlaceholder="Select model"
				hasModelOptions
				canConfigureAgentSetup={false}
				initialValue=""
				onContentChange={vi.fn()}
				planModeEnabled={false}
				onPlanModeToggle={vi.fn()}
				isModelCatalogLoading={false}
			/>,
		);

		fireEvent.drop(screen.getByRole("textbox", { name: "Chat message" }), {
			dataTransfer: {
				files: [createMockFile("dataset.zip", "application/zip")],
			},
		});

		expect(onWorkspaceAttach).not.toHaveBeenCalled();
		expect(onAttach).not.toHaveBeenCalled();
		expect(toastError).toHaveBeenCalledWith(
			"This file type is uploaded into the chat's workspace. Attach a running workspace to the chat, then try again.",
		);
	});

	it("refuses workspace files while a send is pending", () => {
		const onAttach = vi.fn();
		const onWorkspaceAttach = vi.fn();
		const toastError = vi.spyOn(toast, "error");

		renderInput(
			<AgentChatInput
				onSend={vi.fn()}
				onAttach={onAttach}
				attachments={[]}
				workspaceUploads={{
					uploads: [],
					onAttach: onWorkspaceAttach,
					onRemove: vi.fn(),
				}}
				isDisabled={false}
				isLoading
				selectedModel={modelOptions[0].id}
				onModelChange={vi.fn()}
				modelOptions={modelOptions}
				modelSelectorPlaceholder="Select model"
				hasModelOptions
				canConfigureAgentSetup={false}
				initialValue=""
				onContentChange={vi.fn()}
				planModeEnabled={false}
				onPlanModeToggle={vi.fn()}
				isModelCatalogLoading={false}
			/>,
		);

		// The post-send reset would discard the chip after the bytes
		// already landed, so the drop is refused with a wait message
		// rather than the "attach a workspace" one.
		fireEvent.drop(screen.getByRole("textbox", { name: "Chat message" }), {
			dataTransfer: {
				files: [createMockFile("dataset.zip", "application/zip")],
			},
		});

		expect(onWorkspaceAttach).not.toHaveBeenCalled();
		expect(onAttach).not.toHaveBeenCalled();
		expect(toastError).toHaveBeenCalledWith(
			"Wait for the current message to finish sending, then add the file again.",
		);
	});

	it("refuses pasted workspace files while a send is pending", () => {
		const onAttach = vi.fn();
		const onWorkspaceAttach = vi.fn();
		const toastError = vi.spyOn(toast, "error");

		renderInput(
			<AgentChatInput
				onSend={vi.fn()}
				onAttach={onAttach}
				attachments={[]}
				workspaceUploads={{
					uploads: [],
					onAttach: onWorkspaceAttach,
					onRemove: vi.fn(),
				}}
				isDisabled={false}
				isLoading
				selectedModel={modelOptions[0].id}
				onModelChange={vi.fn()}
				modelOptions={modelOptions}
				modelSelectorPlaceholder="Select model"
				hasModelOptions
				canConfigureAgentSetup={false}
				initialValue=""
				onContentChange={vi.fn()}
				planModeEnabled={false}
				onPlanModeToggle={vi.fn()}
				isModelCatalogLoading={false}
			/>,
		);

		fireEvent.paste(screen.getByRole("textbox", { name: "Chat message" }), {
			clipboardData: {
				files: [createMockFile("dataset.zip", "application/zip")],
				types: ["Files"],
				getData: () => "",
			},
		});

		expect(onWorkspaceAttach).not.toHaveBeenCalled();
		expect(onAttach).not.toHaveBeenCalled();
		expect(toastError).toHaveBeenCalledWith(
			"Wait for the current message to finish sending, then add the file again.",
		);
	});

	it("asks for a workspace when workspace uploads are wired but unavailable", () => {
		const onAttach = vi.fn();
		const toastError = vi.spyOn(toast, "error");

		renderInput(
			<AgentChatInput
				onSend={vi.fn()}
				onAttach={onAttach}
				attachments={[]}
				workspaceUploads={{
					uploads: [],
					onAttach: undefined,
					onRemove: vi.fn(),
				}}
				isDisabled={false}
				isLoading={false}
				selectedModel={modelOptions[0].id}
				onModelChange={vi.fn()}
				modelOptions={modelOptions}
				modelSelectorPlaceholder="Select model"
				hasModelOptions
				canConfigureAgentSetup={false}
				initialValue=""
				onContentChange={vi.fn()}
				planModeEnabled={false}
				onPlanModeToggle={vi.fn()}
				isModelCatalogLoading={false}
			/>,
		);

		const zip = createMockFile("archive.zip", "application/zip");
		fireEvent.drop(screen.getByRole("textbox", { name: "Chat message" }), {
			dataTransfer: { files: [zip] },
		});

		expect(onAttach).not.toHaveBeenCalled();
		expect(toastError).toHaveBeenCalledWith(
			"This file type is uploaded into the chat's workspace. Attach a running workspace to the chat, then try again.",
		);
	});

	it.each([
		["sends the queue head when nothing is under edit", {}, true],
		[
			"does not send the queue head while the composer edits a message",
			{ editingKind: "queued" },
			false,
		],
		[
			"does not send a queue head whose begin request is pending",
			{ queuedMessageUnderEditID: MockChatQueuedMessage.id },
			false,
		],
		[
			"does not send a steer head",
			{
				queuedMessages: [{ ...MockChatQueuedMessage, busy_behavior: "steer" }],
			},
			false,
		],
	] satisfies Array<
		[string, Partial<React.ComponentProps<typeof AgentChatInput>>, boolean]
	>)("Enter with an empty composer %s", async (_name, props, sendsHead) => {
		const user = userEvent.setup();
		const onPromoteQueuedMessage = vi.fn();

		renderInput(
			<AgentChatInput
				onSend={vi.fn()}
				isDisabled={false}
				isLoading={false}
				selectedModel={modelOptions[0].id}
				onModelChange={vi.fn()}
				modelOptions={modelOptions}
				modelSelectorPlaceholder="Select model"
				hasModelOptions
				canConfigureAgentSetup={false}
				initialValue=""
				onContentChange={vi.fn()}
				planModeEnabled={false}
				onPlanModeToggle={vi.fn()}
				isModelCatalogLoading={false}
				queuedMessages={[MockChatQueuedMessage]}
				onPromoteQueuedMessage={onPromoteQueuedMessage}
				{...props}
			/>,
		);

		// Plain Enter sends only once the shortcut preference has loaded.
		await waitFor(() => {
			expect(
				screen.getByRole("button", { name: /^(Send|Queue|Save edit)$/ }),
			).toHaveAttribute("aria-keyshortcuts", "Enter");
		});
		await user.click(screen.getByRole("textbox", { name: "Chat message" }));
		await user.keyboard("{Enter}");
		if (sendsHead) {
			expect(onPromoteQueuedMessage).toHaveBeenCalledWith(
				MockChatQueuedMessage.id,
			);
		} else {
			expect(onPromoteQueuedMessage).not.toHaveBeenCalled();
		}
	});

	it("does not write mobile dropdown variables on the root element at desktop widths", async () => {
		stubViewport(false, belowMdViewportMediaQuery);
		const user = userEvent.setup();
		const setProperty = vi.spyOn(document.documentElement.style, "setProperty");

		renderInput(<AgentChatInput {...inputProps} />);
		const textbox = screen.getByRole("textbox", { name: "Chat message" });
		await user.click(textbox);
		await user.keyboard("when");

		const rootWrites = setProperty.mock.calls.filter(([name]) =>
			name.startsWith("--mobile-dropdown-"),
		);
		expect(rootWrites).toEqual([]);
		for (const name of mobileDropdownVariables) {
			expect(document.documentElement.style.getPropertyValue(name)).toBe("");
		}
	});

	it("writes mobile dropdown variables below the md breakpoint and removes them on unmount", () => {
		stubViewport(true, belowMdViewportMediaQuery);

		const { unmount } = renderInput(<AgentChatInput {...inputProps} />);
		for (const name of mobileDropdownVariables) {
			expect(document.documentElement.style.getPropertyValue(name)).toMatch(
				/^\d+px$/,
			);
		}

		unmount();
		for (const name of mobileDropdownVariables) {
			expect(document.documentElement.style.getPropertyValue(name)).toBe("");
		}
	});

	it("detaches a linked workspace from the workspace menu even when input is disabled", async () => {
		const user = userEvent.setup();
		const onWorkspaceChange = vi.fn();

		renderInput(
			<UncheckSelectedWorkspaceFromPicker
				onWorkspaceChange={onWorkspaceChange}
			/>,
		);

		await user.click(
			screen.getByRole("button", {
				name: `${MockWorkspace.name} workspace menu`,
			}),
		);
		await user.click(
			await screen.findByRole("menuitem", { name: "Detach workspace" }),
		);
		expect(onWorkspaceChange).toHaveBeenCalledWith(null);
	});

	it("returns focus to the editor on one outside click and lets the user reopen the overflow menu to detach", async () => {
		const user = userEvent.setup();
		const onWorkspaceChange = vi.fn();
		// Each badge fills the available width, forcing both into overflow.
		vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(
			new DOMRect(0, 0, 120, 28),
		);

		renderInput(
			<LongWorkspaceNameMobile onWorkspaceChange={onWorkspaceChange} />,
		);

		const overflowPill = await screen.findByRole("button", {
			name: /more item/,
		});
		const openWorkspaceMenu = async () => {
			await user.click(overflowPill);
			const popover = await screen.findByRole("dialog", {
				name: "More chat tools",
			});
			await user.click(
				within(popover).getByRole("button", { name: /workspace menu/ }),
			);
			return screen.findByRole("menuitem", { name: "Detach workspace" });
		};
		const editor = screen.getByRole("textbox", { name: "Chat message" });
		await openWorkspaceMenu();
		await user.click(editor);
		expect(editor).toHaveFocus();
		await user.click(await openWorkspaceMenu());
		expect(onWorkspaceChange).toHaveBeenCalledWith(null);
	});
});
