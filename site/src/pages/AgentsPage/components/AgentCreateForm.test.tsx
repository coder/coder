import { composeStories } from "@storybook/react-vite";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { StrictMode } from "react";
import { QueryClient } from "react-query";
import { MemoryRouter } from "react-router";
import {
	afterEach,
	beforeAll,
	beforeEach,
	describe,
	expect,
	it,
	vi,
} from "vitest";
import { AppProviders } from "#/AppProviders";
import { API } from "#/api/api";
import { chatProjectSkillsKey } from "#/api/queries/chatProjectSkills";
import { chatProjectsKey } from "#/api/queries/chatProjects";
import {
	mcpServerConfigsKey,
	organizationChatModelsKey,
	userChatPersonalModelOverrides,
	userChatPersonalModelOverridesKey,
} from "#/api/queries/chats";
import {
	organizationSkillPreferencesKey,
	organizationSkillsKey,
} from "#/api/queries/organizationSkills";
import { permittedOrganizationsKey } from "#/api/queries/organizations";
import { userSkillsKey } from "#/api/queries/userSkills";
import { preferenceSettingsKey } from "#/api/queries/users";
import type * as TypesGen from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { MockMCPServerConfig } from "#/testHelpers/chatEntities";
import {
	MockChatModel,
	MockChatModelProviderDescriptor,
	MockDefaultChatModel,
	MockUnsetUserChatPersonalModelOverrides,
} from "#/testHelpers/chatModels";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockChatProject,
	MockDefaultOrganization,
	MockOrganization2,
	MockUserPreferenceSettings,
	MockWorkspace,
	MockWorkspaceAgent,
} from "#/testHelpers/entities";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import {
	MockOrganizationSkillPreferences,
	MockSkill,
} from "#/testHelpers/skills";
import { persistedAttachmentsStorageKey } from "../hooks/useFileAttachments";
import { readAgentAttachmentText } from "../utils/fileAttachmentLimits";
import { mcpSelectionStorageKey } from "../utils/mcpSelection";
import {
	getReasoningEffortForModel,
	saveReasoningEffortForModel,
} from "../utils/reasoningEffort";
import {
	AgentCreateForm,
	type CreateChatOptions,
	draftStorageKeys,
	emptyInputStorageKey,
	selectedOrganizationIdStorageKey,
	selectedWorkspaceIdStorageKey,
} from "./AgentCreateForm";
import * as stories from "./AgentCreateForm.stories";
import { serializeMessageDraft } from "./ChatMessageInput/SkillInvocationNode";

const dashboard = vi.hoisted((): { showOrganizations: boolean } => ({
	showOrganizations: false,
}));

vi.mock("#/modules/dashboard/useDashboard", async () => {
	const { MockDefaultOrganization, MockOrganization2 } = await import(
		"#/testHelpers/entities"
	);
	return {
		useDashboard: () => ({
			organizations: [MockDefaultOrganization, MockOrganization2],
			showOrganizations: dashboard.showOrganizations,
		}),
	};
});

const workspaceUploadUnavailableMessage =
	"This file type is uploaded into the chat's workspace. Select a running workspace, then try again.";
const removedQueuedFileMessage = "Removed 1 file that uploads to the workspace";
const attachDuringSubmitMessage =
	"Wait for the current message to finish sending, then add the file again.";

const mockModelCatalog: TypesGen.OrganizationChatModelsResponse = {
	models: [
		{
			...MockChatModel,
			organization_id: MockDefaultOrganization.id,
			is_default: true,
		},
	],
	providers: [MockChatModelProviderDescriptor],
	unsupported_providers: [],
};

const mockPersonalModelOverrides: TypesGen.UserChatPersonalModelOverridesResponse =
	{
		enabled: false,
		root: {
			context: "root",
			mode: "chat_default",
			model_config_id: "",
			is_set: false,
		},
		general: {
			context: "general",
			mode: "deployment_default",
			model_config_id: "",
			is_set: false,
		},
		explore: {
			context: "explore",
			mode: "deployment_default",
			model_config_id: "",
			is_set: false,
		},
		deployment_defaults: {
			general: { context: "general", model_config_id: "" },
			explore: { context: "explore", model_config_id: "" },
		},
	};

const mockWorkspace: TypesGen.Workspace = {
	...MockWorkspace,
	id: "ws-1",
	name: "my-project",
};

const mockDisconnectedWorkspace: TypesGen.Workspace = {
	...mockWorkspace,
	latest_build: {
		...mockWorkspace.latest_build,
		resources: [
			{
				...mockWorkspace.latest_build.resources[0],
				agents: [{ ...MockWorkspaceAgent, status: "disconnected" }],
			},
		],
	},
};

const mockStoppedWorkspace: TypesGen.Workspace = {
	...mockDisconnectedWorkspace,
	id: "ws-stopped",
	name: "stopped-project",
	latest_build: {
		...mockDisconnectedWorkspace.latest_build,
		status: "stopped",
	},
};

const createQueryClient = () => {
	const queryClient = new QueryClient({
		defaultOptions: {
			queries: { retry: false, staleTime: Number.POSITIVE_INFINITY },
		},
	});
	queryClient.setQueryData(
		organizationChatModelsKey(MockDefaultOrganization.id),
		mockModelCatalog,
	);
	queryClient.setQueryData(
		userChatPersonalModelOverrides(MockDefaultOrganization.id).queryKey,
		mockPersonalModelOverrides,
	);
	queryClient.setQueryData(mcpServerConfigsKey(MockDefaultOrganization.id), []);
	queryClient.setQueryData(preferenceSettingsKey, MockUserPreferenceSettings);
	queryClient.setQueryData(
		permittedOrganizationsKey({
			object: { resource_type: "chat", owner_id: "me" },
			action: "create",
		}),
		[MockDefaultOrganization, MockOrganization2],
	);
	return queryClient;
};

type FormProps = React.ComponentProps<typeof AgentCreateForm>;

const {
	Default,
	ManualSelectionOverridesRootChatDefault,
	PersistedReasoningEffortOutranksRootOverride,
	DelayedAuthorizationResolvesPermittedOrganization,
	WithOrganizationPicker,
	RestrictedMultiOrganizationUser,
} = composeStories(stories);

const renderForm = (
	props: Partial<FormProps> = {},
	{
		queryClient = createQueryClient(),
		Form = AgentCreateForm,
	}: { queryClient?: QueryClient; Form?: React.ComponentType<FormProps> } = {},
) => {
	const onCreateChat = vi
		.fn<FormProps["onCreateChat"]>()
		.mockResolvedValue(undefined);
	const renderTree = (overrides: Partial<FormProps>) => (
		<AppProviders queryClient={queryClient}>
			<MemoryRouter>
				<Form
					onCreateChat={onCreateChat}
					isCreating={false}
					createError={undefined}
					canCreateChat
					canConfigureAgentSetup={false}
					workspaceCount={1}
					workspaceOptions={[mockWorkspace]}
					workspacesError={undefined}
					isWorkspacesLoading={false}
					{...props}
					{...overrides}
				/>
			</MemoryRouter>
		</AppProviders>
	);
	const { rerender, unmount } = render(renderTree({}));
	return {
		onCreateChat,
		unmount,
		rerender: (overrides: Partial<FormProps>) =>
			rerender(renderTree(overrides)),
	};
};

// applyAccept stays on so these tests fail if the picker's accept
// attribute filters out workspace-routed types.
const user = () => userEvent.setup({ applyAccept: true });

const attachZipFile = async () => {
	const zip = new File([new Uint8Array([0x50, 0x4b, 3, 4])], "bundle.zip", {
		type: "application/zip",
	});
	await user().upload(screen.getByTestId("chat-attachment-file-input"), zip);
};

const attachImageFile = async () => {
	const image = new File(["png"], "image.png", { type: "image/png" });
	await user().upload(screen.getByTestId("chat-attachment-file-input"), image);
};

const typeMessage = async (message: string) => {
	await user().click(screen.getByRole("textbox", { name: "Chat message" }));
	await user().paste(message);
};

const clickSend = async () => {
	const sendButton = screen.getByRole("button", { name: "Send" });
	await waitFor(() => expect(sendButton).toHaveProperty("disabled", false));
	await user().click(sendButton);
};

const submitMessage = async (message: string) => {
	await typeMessage(message);
	await clickSend();
};

const submittedOptions = (
	onCreateChat: ReturnType<typeof renderForm>["onCreateChat"],
): CreateChatOptions => {
	const options = onCreateChat.mock.calls[0]?.[0];
	if (!options) {
		throw new Error("Expected onCreateChat to be called.");
	}
	return options;
};

beforeAll(() => {
	Object.defineProperty(Range.prototype, "getBoundingClientRect", {
		configurable: true,
		value: () => new DOMRect(0, 0, 1, 16),
	});
});

describe("AgentCreateForm workspace file uploads", () => {
	beforeEach(() => {
		localStorage.clear();
		dashboard.showOrganizations = false;
		vi.spyOn(toast, "error");
		vi.spyOn(toast, "warning");
	});

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("submits queued workspace files with an upload callback", async () => {
		localStorage.setItem("agents.selected-workspace-id", mockWorkspace.id);
		const { onCreateChat } = renderForm();

		await attachZipFile();
		await submitMessage("inspect this archive");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat)).toMatchObject({
			message: "inspect this archive",
			workspaceId: mockWorkspace.id,
			uploadWorkspaceFiles: expect.any(Function),
		});
	});

	it("omits the upload callback for text-only submits", async () => {
		localStorage.setItem("agents.selected-workspace-id", mockWorkspace.id);
		const { onCreateChat } = renderForm();

		await submitMessage("plain text message");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).uploadWorkspaceFiles).toBeUndefined();
	});

	it("submits a skill chosen from the slash menu as a composer part", async () => {
		const queryClient = createQueryClient();
		queryClient.setQueryData(userSkillsKey(), [MockSkill]);
		queryClient.setQueryData(
			organizationSkillsKey(MockDefaultOrganization.id),
			[],
		);
		const { onCreateChat } = renderForm({}, { queryClient });

		await typeMessage("/");
		await user().click(await screen.findByRole("option", { name: /skill/ }));
		await clickSend();

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).composerParts).toContainEqual({
			type: "skill-invocation",
			source: "personal",
			name: MockSkill.name,
		});
	});

	it("rejects workspace files when no workspace is selected", async () => {
		const { onCreateChat } = renderForm();

		await attachZipFile();
		await submitMessage("inspect this archive");

		expect(toast.error).toHaveBeenCalledWith(workspaceUploadUnavailableMessage);
		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).uploadWorkspaceFiles).toBeUndefined();
	});

	it("rejects workspace files when the selected agent is disconnected", async () => {
		localStorage.setItem(
			"agents.selected-workspace-id",
			mockStoppedWorkspace.id,
		);
		const { onCreateChat } = renderForm({
			workspaceOptions: [mockStoppedWorkspace],
		});

		await attachZipFile();
		await submitMessage("inspect this archive");

		expect(toast.error).toHaveBeenCalledWith(workspaceUploadUnavailableMessage);
		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).uploadWorkspaceFiles).toBeUndefined();
	});

	it("locks the scope controls while the upload submit is pending", async () => {
		dashboard.showOrganizations = true;
		localStorage.setItem("agents.selected-workspace-id", mockWorkspace.id);
		const { onCreateChat } = renderForm();
		onCreateChat.mockReturnValue(new Promise<void>(() => {}));

		await attachZipFile();
		await submitMessage("inspect this archive");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(
			screen.getByRole("button", { name: /^Organization:/ }),
		).toHaveProperty("disabled", true);
		expect(screen.getByRole("button", { name: "More options" })).toHaveProperty(
			"disabled",
			true,
		);
	});

	it("ignores further submits after the chat was created", async () => {
		localStorage.setItem("agents.selected-workspace-id", mockWorkspace.id);
		const { onCreateChat } = renderForm();

		await attachZipFile();
		await submitMessage("inspect this archive");
		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		// The page navigates after onCreateChat resolves; until then the
		// retained draft must not create a second chat.
		await user().click(screen.getByRole("button", { name: "Send" }));

		expect(onCreateChat).toHaveBeenCalledTimes(1);
	});

	it("rejects attachments while the submit is pending", async () => {
		localStorage.setItem("agents.selected-workspace-id", mockWorkspace.id);
		const { onCreateChat } = renderForm();
		onCreateChat.mockReturnValue(new Promise<void>(() => {}));

		await attachZipFile();
		await submitMessage("inspect this archive");
		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		await attachImageFile();

		expect(toast.error).toHaveBeenCalledWith(attachDuringSubmitMessage);
	});

	it("rejects pasted files while the submit is pending", async () => {
		localStorage.setItem("agents.selected-workspace-id", mockWorkspace.id);
		const { onCreateChat } = renderForm();
		onCreateChat.mockReturnValue(new Promise<void>(() => {}));

		await attachZipFile();
		await submitMessage("inspect this archive");
		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		fireEvent.paste(screen.getByRole("textbox", { name: "Chat message" }), {
			clipboardData: {
				files: [new File(["png"], "image.png", { type: "image/png" })],
				types: ["Files"],
				getData: () => "",
			},
		});

		expect(toast.error).toHaveBeenCalledWith(attachDuringSubmitMessage);
	});

	it("rejects workspace files after the chat was created", async () => {
		localStorage.setItem("agents.selected-workspace-id", mockWorkspace.id);
		const { onCreateChat } = renderForm();

		await attachZipFile();
		await submitMessage("inspect this archive");
		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		await attachZipFile();

		expect(toast.error).toHaveBeenCalledWith(attachDuringSubmitMessage);
	});

	it("drops queued files when the workspace is detached", async () => {
		localStorage.setItem("agents.selected-workspace-id", mockWorkspace.id);
		const { onCreateChat } = renderForm();

		await attachZipFile();
		await user().click(
			screen.getByRole("button", { name: "Remove workspace my-project" }),
		);

		await waitFor(() =>
			expect(toast.warning).toHaveBeenCalledWith(removedQueuedFileMessage),
		);
		await submitMessage("plain text message");
		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).uploadWorkspaceFiles).toBeUndefined();
	});

	it("drops queued files when switching to a stopped workspace", async () => {
		localStorage.setItem("agents.selected-workspace-id", mockWorkspace.id);
		renderForm({
			workspaceCount: 2,
			workspaceOptions: [mockWorkspace, mockStoppedWorkspace],
		});

		await attachZipFile();
		await user().click(screen.getByRole("button", { name: "More options" }));
		await user().click(
			await screen.findByRole("button", { name: /Attach workspace/ }),
		);
		await user().click(await screen.findByText("stopped-project"));

		await waitFor(() =>
			expect(toast.warning).toHaveBeenCalledWith(removedQueuedFileMessage),
		);
	});

	it("keeps queued files when an organization change is cancelled", async () => {
		dashboard.showOrganizations = true;
		localStorage.setItem("agents.selected-workspace-id", mockWorkspace.id);
		const { onCreateChat } = renderForm();

		await attachZipFile();
		await user().click(screen.getByRole("button", { name: /^Organization:/ }));
		await user().click(await screen.findByText("My Organization 2"));
		await user().click(await screen.findByRole("button", { name: /cancel/i }));
		await submitMessage("inspect this archive");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat)).toMatchObject({
			organizationId: MockDefaultOrganization.id,
			workspaceId: mockWorkspace.id,
			uploadWorkspaceFiles: expect.any(Function),
		});
	});

	it("keeps queued files across an agent status flap on the same workspace", async () => {
		localStorage.setItem("agents.selected-workspace-id", mockWorkspace.id);
		const { onCreateChat, rerender } = renderForm();

		await attachZipFile();
		rerender({ workspaceOptions: [mockDisconnectedWorkspace] });
		await submitMessage("inspect this archive");

		expect(toast.error).toHaveBeenCalledWith(workspaceUploadUnavailableMessage);
		expect(onCreateChat).not.toHaveBeenCalled();

		rerender({ workspaceOptions: [mockWorkspace] });
		await clickSend();

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).uploadWorkspaceFiles).toEqual(
			expect.any(Function),
		);
		expect(toast.warning).not.toHaveBeenCalledWith(removedQueuedFileMessage);
	});
});

const userDraftAttachments = JSON.stringify([
	{
		fileId: "user-draft-file",
		fileName: "notes.txt",
		fileType: "text/plain",
		lastModified: 1000,
		organizationId: MockDefaultOrganization.id,
	},
]);

afterEach(() => {
	vi.restoreAllMocks();
	localStorage.clear();
	dashboard.showOrganizations = false;
});

const mockChatCreatePermissions = (permitted: (id: string) => boolean) =>
	http.post("/api/v2/authcheck", async ({ request }) => {
		const { checks } = (await request.json()) as {
			checks: Record<string, unknown>;
		};
		return HttpResponse.json(
			Object.fromEntries(
				Object.keys(checks).map((key) => [key, permitted(key)]),
			),
		);
	});

describe("AgentCreateForm organization lock", () => {
	beforeEach(() => {
		dashboard.showOrganizations = true;
		server.use(
			http.get("/api/v2/organizations", () =>
				HttpResponse.json([MockDefaultOrganization, MockOrganization2]),
			),
		);
	});

	const projectInOrg2 = {
		id: "project-1",
		organization_id: MockOrganization2.id,
	};

	// The default renderForm client pre-seeds permissions; these tests serve
	// their own through MSW.
	const renderLockTest = (props: Partial<FormProps>) =>
		renderForm(props, { queryClient: createTestQueryClient() });

	const recordMCPRequests = () => {
		const requests: string[] = [];
		server.use(
			http.get(
				"/api/v2/organizations/:organization/mcp-servers",
				({ params }) => {
					requests.push(String(params.organization));
					return HttpResponse.json([]);
				},
			),
		);
		return requests;
	};

	it("saves a workspace picked in the plain composer", async () => {
		renderForm();

		await user().click(screen.getByRole("button", { name: "More options" }));
		await user().click(
			await screen.findByRole("button", { name: /Attach workspace/ }),
		);
		await user().click(
			await screen.findByRole("option", {
				name: new RegExp(mockWorkspace.name),
			}),
		);

		await waitFor(() => {
			expect(localStorage.getItem(selectedWorkspaceIdStorageKey)).toBe(
				mockWorkspace.id,
			);
		});
	});

	it("submits the project's ID", async () => {
		const { onCreateChat } = renderForm({
			project: { id: "project-1", organization_id: MockDefaultOrganization.id },
		});

		await submitMessage("hello project");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).projectId).toBe("project-1");
	});

	it("does not save the user's defaults from choices made in a project", async () => {
		localStorage.setItem(
			selectedOrganizationIdStorageKey,
			MockDefaultOrganization.id,
		);
		localStorage.setItem(selectedWorkspaceIdStorageKey, "ws-default-org");
		server.use(mockChatCreatePermissions(() => true));
		const mcpRequests = recordMCPRequests();
		const projectWorkspace: TypesGen.Workspace = {
			...mockWorkspace,
			id: "ws-org2",
			name: "project-workspace",
			organization_id: MockOrganization2.id,
		};

		const { unmount } = renderLockTest({
			workspaceOptions: [projectWorkspace],
			project: projectInOrg2,
		});
		await waitFor(() => {
			expect(mcpRequests).toContain(MockOrganization2.id);
		});
		await user().click(screen.getByRole("button", { name: "More options" }));
		await user().click(
			await screen.findByRole("button", { name: /Attach workspace/ }),
		);
		await user().click(
			await screen.findByRole("option", { name: /project-workspace/ }),
		);

		expect(localStorage.getItem(selectedOrganizationIdStorageKey)).toBe(
			MockDefaultOrganization.id,
		);
		expect(localStorage.getItem(selectedWorkspaceIdStorageKey)).toBe(
			"ws-default-org",
		);
		unmount();
	});

	it("keeps the user's saved organization when a project loads after it was revoked", async () => {
		localStorage.setItem(
			selectedOrganizationIdStorageKey,
			MockDefaultOrganization.id,
		);
		server.use(mockChatCreatePermissions((id) => id === MockOrganization2.id));
		const mcpRequests = recordMCPRequests();

		const { unmount } = renderLockTest({ project: projectInOrg2 });
		await waitFor(() => {
			expect(mcpRequests).toContain(MockOrganization2.id);
		});

		expect(localStorage.getItem(selectedOrganizationIdStorageKey)).toBe(
			MockDefaultOrganization.id,
		);
		unmount();
	});

	it("does not adopt the project's organization as the user's default", async () => {
		server.use(mockChatCreatePermissions(() => true));
		const mcpRequests = recordMCPRequests();

		const { unmount } = renderLockTest({ project: projectInOrg2 });
		await waitFor(() => {
			expect(mcpRequests).toContain(MockOrganization2.id);
		});
		expect(localStorage.getItem(selectedOrganizationIdStorageKey)).toBeNull();
		unmount();

		renderLockTest({});
		await waitFor(() => {
			expect(localStorage.getItem(selectedOrganizationIdStorageKey)).toBe(
				MockDefaultOrganization.id,
			);
		});
	});

	it("does not save an MCP choice made in a project", async () => {
		const queryClient = createQueryClient();
		queryClient.setQueryData(mcpServerConfigsKey(MockDefaultOrganization.id), [
			{
				...MockMCPServerConfig,
				id: "mcp-notion",
				display_name: "Notion",
				availability: "default_off",
			},
		]);

		const { onCreateChat } = renderForm(
			{
				project: {
					id: "project-1",
					organization_id: MockDefaultOrganization.id,
				},
			},
			{ queryClient },
		);
		await user().click(screen.getByRole("button", { name: "More options" }));
		await user().click(
			await screen.findByRole("button", { name: /MCP servers/ }),
		);
		await user().click(
			await screen.findByRole("switch", { name: "Enable Notion" }),
		);

		await submitMessage("hello project");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).mcpServerIds).toEqual(["mcp-notion"]);
		expect(
			localStorage.getItem(mcpSelectionStorageKey(MockDefaultOrganization.id)),
		).toBeNull();
	});

	it("starts a fresh draft when the project changes", async () => {
		const { onCreateChat, rerender } = renderForm({
			project: { id: "project-a", organization_id: MockDefaultOrganization.id },
		});
		await typeMessage("draft for A");
		await waitFor(() => {
			expect(
				localStorage.getItem(draftStorageKeys("project-a").text),
			).toContain("draft for A");
		});
		const draftA = localStorage.getItem(draftStorageKeys("project-a").text);

		rerender({
			project: { id: "project-b", organization_id: MockDefaultOrganization.id },
		});

		await submitMessage("hello B");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).message).toBe("hello B");
		expect(localStorage.getItem(draftStorageKeys("project-a").text)).toBe(
			draftA,
		);
	});

	it("keeps text and attachment drafts separate per project", async () => {
		localStorage.setItem(emptyInputStorageKey, "plain composer draft");
		localStorage.setItem(
			draftStorageKeys("project-2").text,
			"other project draft",
		);
		localStorage.setItem(persistedAttachmentsStorageKey, userDraftAttachments);

		const { onCreateChat } = renderForm({
			project: { id: "project-1", organization_id: MockDefaultOrganization.id },
		});
		// Send enables only after the attachment state is adopted, so a draft
		// restored from the wrong key would be part of the submit.
		await submitMessage("project draft");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		const options = submittedOptions(onCreateChat);
		expect(options.message).toBe("project draft");
		expect(options.fileIDs ?? []).toEqual([]);
		expect(localStorage.getItem(emptyInputStorageKey)).toBe(
			"plain composer draft",
		);
		expect(localStorage.getItem(persistedAttachmentsStorageKey)).toBe(
			userDraftAttachments,
		);
	});

	it("keeps a message typed while permissions load", async () => {
		const permissions = createDeferred<undefined>();
		server.use(
			http.post("/api/v2/authcheck", async ({ request }) => {
				await permissions.promise;
				const { checks } = (await request.json()) as {
					checks: Record<string, unknown>;
				};
				return HttpResponse.json(
					Object.fromEntries(Object.keys(checks).map((key) => [key, true])),
				);
			}),
		);
		const queryClient = createQueryClient();
		queryClient.removeQueries({
			queryKey: permittedOrganizationsKey({
				object: { resource_type: "chat", owner_id: "me" },
				action: "create",
			}),
		});

		const { onCreateChat } = renderForm(
			{
				project: {
					id: "project-1",
					organization_id: MockDefaultOrganization.id,
				},
			},
			{ queryClient },
		);
		// A denial shown before permissions settle would make the composer
		// read-only and drop this input.
		await typeMessage("typed while loading");
		permissions.resolve(undefined);
		await clickSend();

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		const options = submittedOptions(onCreateChat);
		expect(options.message).toBe("typed while loading");
		expect(options.organizationId).toBe(MockDefaultOrganization.id);
	});
});

describe("AgentCreateForm prefill", () => {
	it("uploads the attachment once and sends it with the message, leaving the draft alone", async () => {
		vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
			models: [MockDefaultChatModel],
			providers: [MockChatModelProviderDescriptor],
			unsupported_providers: [],
		});
		vi.spyOn(
			API.experimental,
			"getUserChatPersonalModelOverrides",
		).mockResolvedValue(MockUnsetUserChatPersonalModelOverrides);
		vi.spyOn(API.experimental, "getMCPServerConfigs").mockResolvedValue([]);
		vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
			MockUserPreferenceSettings,
		);
		const uploadChatFile = vi
			.spyOn(API.experimental, "uploadChatFile")
			.mockResolvedValue({ id: "uploaded-logs" });
		localStorage.setItem(emptyInputStorageKey, "draft the user typed earlier");
		localStorage.setItem(persistedAttachmentsStorageKey, userDraftAttachments);
		const onCreateChat = vi.fn().mockResolvedValue(undefined);
		const user = userEvent.setup();

		render(
			<StrictMode>
				<AppProviders queryClient={createTestQueryClient()}>
					<MemoryRouter>
						<AgentCreateForm
							onCreateChat={onCreateChat}
							isCreating={false}
							createError={undefined}
							canCreateChat
							canConfigureAgentSetup={false}
							workspaceCount={0}
							workspaceOptions={[]}
							workspacesError={undefined}
							isWorkspacesLoading={false}
							prefill={{
								message: "Why did this build fail?",
								attachment: {
									name: "workspace-build-logs.txt",
									text: "Error: exit status 1\n",
								},
							}}
						/>
					</MemoryRouter>
				</AppProviders>
			</StrictMode>,
		);

		const sendButton = await screen.findByRole("button", { name: "Send" });
		await waitFor(() => expect(sendButton).toBeEnabled());
		expect(uploadChatFile).toHaveBeenCalledTimes(1);
		const [uploadedFile, uploadOrganizationId] = uploadChatFile.mock.calls[0];
		expect(uploadedFile.name).toBe("workspace-build-logs.txt");
		expect(await readAgentAttachmentText(uploadedFile)).toBe(
			"Error: exit status 1\n",
		);
		expect(uploadOrganizationId).toBe(MockDefaultOrganization.id);
		expect(onCreateChat).not.toHaveBeenCalled();

		await user.click(sendButton);

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(onCreateChat).toHaveBeenCalledWith(
			expect.objectContaining({
				message: "Why did this build fail?",
				fileIDs: ["uploaded-logs"],
				organizationId: MockDefaultOrganization.id,
			}),
		);
		expect(localStorage.getItem(emptyInputStorageKey)).toBe(
			"draft the user typed earlier",
		);
		expect(localStorage.getItem(persistedAttachmentsStorageKey)).toBe(
			userDraftAttachments,
		);
	});
});

describe("AgentCreateForm project picker", () => {
	const otherOrganizationProject: TypesGen.ChatProject = {
		...MockChatProject,
		id: "chat-project-org-2",
		organization_id: MockOrganization2.id,
		name: "Elsewhere",
	};

	const createProjectQueryClient = () => {
		const queryClient = createQueryClient();
		queryClient.setQueryData(chatProjectsKey, [
			MockChatProject,
			otherOrganizationProject,
		]);
		return queryClient;
	};

	const pickProject = async (name: string) => {
		await user().click(
			await screen.findByRole("button", { name: /^Project:/ }),
		);
		await user().click(await screen.findByRole("option", { name }));
	};

	it("creates the chat outside any project by default", async () => {
		const { onCreateChat } = renderForm(
			{},
			{ queryClient: createProjectQueryClient() },
		);

		await screen.findByRole("button", { name: "Project: No project" });
		await submitMessage("no project here");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).projectId).toBeUndefined();
	});

	it("creates the chat in the picked project", async () => {
		const { onCreateChat } = renderForm(
			{},
			{ queryClient: createProjectQueryClient() },
		);

		await pickProject(MockChatProject.name);
		await submitMessage("file this under launch");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).projectId).toBe(MockChatProject.id);
	});

	it("drops organization skill chips when the organization is revoked", async () => {
		dashboard.showOrganizations = true;
		localStorage.setItem(
			selectedOrganizationIdStorageKey,
			MockOrganization2.id,
		);
		const queryClient = createQueryClient();
		queryClient.setQueryData(
			organizationChatModelsKey(MockOrganization2.id),
			mockModelCatalog,
		);
		queryClient.setQueryData(
			userChatPersonalModelOverridesKey(MockOrganization2.id, "me"),
			mockPersonalModelOverrides,
		);
		queryClient.setQueryData(mcpServerConfigsKey(MockOrganization2.id), []);
		queryClient.setQueryData(userSkillsKey(), [
			{ ...MockSkill, name: "notes" },
		]);
		queryClient.setQueryData(organizationSkillsKey(MockOrganization2.id), [
			{ ...MockSkill, name: "review" },
		]);
		queryClient.setQueryData(
			organizationSkillPreferencesKey(MockOrganization2.id),
			MockOrganizationSkillPreferences,
		);
		const { onCreateChat } = renderForm({}, { queryClient });

		await user().click(screen.getByRole("textbox", { name: "Chat message" }));
		for (const name of ["review", "notes"]) {
			await user().paste("/");
			await user().click(
				await screen.findByRole("option", { name: new RegExp(name) }),
			);
		}
		act(() =>
			queryClient.setQueryData(
				permittedOrganizationsKey({
					object: { resource_type: "chat", owner_id: "me" },
					action: "create",
				}),
				[MockDefaultOrganization],
			),
		);
		await submitMessage("organization revoked");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		const options = submittedOptions(onCreateChat);
		expect(options.organizationId).toBe(MockDefaultOrganization.id);
		expect(
			options.composerParts?.filter((part) => part.type === "skill-invocation"),
		).toEqual([
			{ type: "skill-invocation", source: "personal", name: "notes" },
		]);
	});

	it("drops project skill chips from a restored draft without a project", async () => {
		localStorage.setItem(
			draftStorageKeys(undefined).text,
			serializeMessageDraft([
				{
					type: "skill-invocation",
					skill_source: "project",
					skill_name: "triage",
				},
				{ type: "text", text: " carry on" },
			]),
		);
		const { onCreateChat } = renderForm(
			{},
			{ queryClient: createProjectQueryClient() },
		);

		await clickSend();

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).composerParts).toEqual([
			{ type: "text", text: " carry on" },
		]);
	});

	it("drops project skill chips when a refetch removes the picked project", async () => {
		const queryClient = createProjectQueryClient();
		queryClient.setQueryData(userSkillsKey(), []);
		queryClient.setQueryData(
			organizationSkillsKey(MockDefaultOrganization.id),
			[],
		);
		queryClient.setQueryData(chatProjectSkillsKey(MockChatProject.id), [
			{ ...MockSkill, name: "triage" },
		]);
		const { onCreateChat } = renderForm({}, { queryClient });

		await pickProject(MockChatProject.name);
		await typeMessage("/");
		await user().click(await screen.findByRole("option", { name: /triage/ }));
		act(() =>
			queryClient.setQueryData(chatProjectsKey, [otherOrganizationProject]),
		);
		await screen.findByRole("button", { name: "Project: No project" });
		await submitMessage("the project is gone");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).composerParts).not.toContainEqual(
			expect.objectContaining({ type: "skill-invocation" }),
		);
	});

	it("clears the picked project when the organization changes", async () => {
		dashboard.showOrganizations = true;
		const queryClient = createProjectQueryClient();
		queryClient.setQueryData(
			organizationChatModelsKey(MockOrganization2.id),
			mockModelCatalog,
		);
		queryClient.setQueryData(
			userChatPersonalModelOverrides(MockOrganization2.id).queryKey,
			mockPersonalModelOverrides,
		);
		queryClient.setQueryData(mcpServerConfigsKey(MockOrganization2.id), []);
		const { onCreateChat } = renderForm({}, { queryClient });

		await pickProject(MockChatProject.name);
		const switchOrganization = async (name: string) => {
			await user().click(
				screen.getByRole("button", { name: /^Organization:/ }),
			);
			await user().click(await screen.findByRole("option", { name }));
		};
		await switchOrganization(MockOrganization2.display_name);
		await switchOrganization(MockDefaultOrganization.display_name);
		await submitMessage("back in the first organization");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat)).toMatchObject({
			organizationId: MockDefaultOrganization.id,
			projectId: undefined,
		});
	});

	it.each([
		{ list: "refetches", isListLoaded: true, refetchFails: false },
		{ list: "fails to refetch", isListLoaded: true, refetchFails: true },
		{ list: "never loads", isListLoaded: false, refetchFails: true },
	])(
		"selects a project created from the picker when the list $list",
		async ({ isListLoaded, refetchFails }) => {
			const createdProject: TypesGen.ChatProject = {
				...MockChatProject,
				id: "chat-project-new",
				name: "Fresh start",
			};
			const createChatProject = vi
				.spyOn(API.experimental, "createChatProject")
				.mockResolvedValue(createdProject);
			const getChatProjects = vi.spyOn(API.experimental, "getChatProjects");
			if (refetchFails) {
				getChatProjects.mockRejectedValue(new Error("Network down"));
			} else {
				getChatProjects.mockResolvedValue([MockChatProject, createdProject]);
			}
			const { onCreateChat } = renderForm(
				{},
				{
					queryClient: isListLoaded
						? createProjectQueryClient()
						: createQueryClient(),
				},
			);

			await user().click(
				await screen.findByRole("button", { name: /^Project:/ }),
			);
			await user().click(
				await screen.findByRole("button", { name: "New project" }),
			);
			await user().type(
				await screen.findByRole("textbox", { name: /Project name/ }),
				createdProject.name,
			);
			await user().click(
				screen.getByRole("button", { name: "Create project" }),
			);
			// The modal hides the composer until it closes.
			await screen.findByRole("button", {
				name: `Project: ${createdProject.name}`,
			});
			await submitMessage("start fresh");

			await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
			expect(createChatProject).toHaveBeenCalledWith(
				MockDefaultOrganization.id,
				expect.objectContaining({ name: createdProject.name }),
			);
			expect(getChatProjects).toHaveBeenCalled();
			expect(submittedOptions(onCreateChat).projectId).toBe(createdProject.id);
		},
	);
});

describe("AgentCreateForm project actions", () => {
	it("inserts a project action's skill into the new chat", async () => {
		const queryClient = createQueryClient();
		queryClient.setQueryData(chatProjectSkillsKey(MockChatProject.id), [
			{ ...MockSkill, name: "triage", action: true },
		]);
		const { onCreateChat } = renderForm(
			{ project: MockChatProject },
			{ queryClient },
		);

		await user().click(await screen.findByRole("button", { name: "triage" }));
		await clickSend();

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).composerParts).toContainEqual({
			type: "skill-invocation",
			source: "project",
			name: "triage",
		});
	});
});

describe("AgentCreateForm reasoning effort", () => {
	it("sends a stored effort the model stopped offering at the nearest selectable level", async () => {
		const mockReasoningModel: TypesGen.ChatModel = {
			...MockDefaultChatModel,
			reasoning_efforts: ["low", "medium", "high"],
			default_reasoning_effort: "medium",
		};
		const queryClient = createQueryClient();
		queryClient.setQueryData(
			organizationChatModelsKey(MockDefaultOrganization.id),
			{ ...mockModelCatalog, models: [mockReasoningModel] },
		);
		queryClient.setQueryData(
			userChatPersonalModelOverridesKey(MockDefaultOrganization.id, "me"),
			{
				...MockUnsetUserChatPersonalModelOverrides,
				root: {
					context: "root",
					mode: "model",
					model_config_id: mockReasoningModel.id,
					reasoning_effort: "low",
					is_set: true,
				},
			},
		);
		saveReasoningEffortForModel(mockReasoningModel.id, "max");
		const { onCreateChat } = renderForm({}, { queryClient });

		await submitMessage("think as hard as the model allows");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).reasoningEffort).toBe("high");
		expect(getReasoningEffortForModel(mockReasoningModel.id)).toBe("max");
	});
});

describe("AgentCreateForm model overrides and reasoning effort", () => {
	const modelID = "model-config-1";
	const claudeModelConfigID = "model-config-claude";

	const buildModelConfig = (
		overrides: Partial<TypesGen.ChatModel> = {},
	): TypesGen.ChatModel => ({
		...MockChatModel,
		id: modelID,
		organization_id: MockDefaultOrganization.id,
		model: "gpt-4o",
		display_name: "GPT-4o",
		...overrides,
	});

	const twoModelCatalog: TypesGen.OrganizationChatModelsResponse = {
		models: [
			buildModelConfig({ is_default: true }),
			buildModelConfig({
				id: claudeModelConfigID,
				ai_provider_id: "provider-anthropic",
				model: "claude-sonnet-4",
				display_name: "Claude Sonnet 4",
				context_limit: 200_000,
			}),
		],
		providers: [
			MockChatModelProviderDescriptor,
			{
				...MockChatModelProviderDescriptor,
				id: "provider-anthropic",
				type: "anthropic",
				display_name: "Anthropic",
			},
		],
		unsupported_providers: [],
	};

	const effortModelCatalog: TypesGen.OrganizationChatModelsResponse = {
		...twoModelCatalog,
		models: [
			buildModelConfig({
				is_default: true,
				model_config: { reasoning_effort: { default: "medium" } },
				reasoning_efforts: [
					"none",
					"minimal",
					"low",
					"medium",
					"high",
					"xhigh",
					"max",
				],
				default_reasoning_effort: "medium",
			}),
			buildModelConfig({
				id: claudeModelConfigID,
				ai_provider_id: "provider-anthropic",
				model: "claude-sonnet-4",
				display_name: "Claude Sonnet 4",
				context_limit: 200_000,
				model_config: { reasoning_effort: { default: "low" } },
				reasoning_efforts: ["low", "medium"],
				default_reasoning_effort: "low",
			}),
		],
	};

	const buildRootOverrideResponse = (
		root: Partial<TypesGen.ChatPersonalModelOverride> = {},
	): TypesGen.UserChatPersonalModelOverridesResponse => ({
		...MockUnsetUserChatPersonalModelOverrides,
		root: {
			context: "root",
			mode: "chat_default",
			model_config_id: "",
			is_set: true,
			...root,
		},
	});

	const createModelQueryClient = ({
		catalog = twoModelCatalog,
		overrides = buildRootOverrideResponse({ is_set: false }),
	}: {
		catalog?: TypesGen.OrganizationChatModelsResponse;
		overrides?: TypesGen.UserChatPersonalModelOverridesResponse;
	} = {}) => {
		const queryClient = createQueryClient();
		queryClient.setQueryData(
			organizationChatModelsKey(MockDefaultOrganization.id),
			catalog,
		);
		queryClient.setQueryData(
			userChatPersonalModelOverrides(MockDefaultOrganization.id).queryKey,
			overrides,
		);
		return queryClient;
	};

	it("submits the root personal model override when mode is model", async () => {
		const queryClient = createModelQueryClient({
			overrides: buildRootOverrideResponse({
				mode: "model",
				model_config_id: claudeModelConfigID,
			}),
		});
		const { onCreateChat } = renderForm({}, { queryClient, Form: Default });

		await screen.findByRole("combobox", { name: "Claude Sonnet 4" });
		await submitMessage("create with saved root model");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).model).toBe(claudeModelConfigID);
	});

	it("submits the organization default model when root override mode is chat_default", async () => {
		const queryClient = createModelQueryClient({
			overrides: buildRootOverrideResponse({
				mode: "chat_default",
				model_config_id: "",
			}),
		});
		const { onCreateChat } = renderForm(
			{},
			{ queryClient, Form: ManualSelectionOverridesRootChatDefault },
		);

		await screen.findByRole("combobox", { name: "GPT-4o" });
		await submitMessage("create with chat default");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).model).toBe(modelID);
	});

	it("falls back to the organization default model when the root override is missing from the catalog", async () => {
		const queryClient = createModelQueryClient({
			overrides: buildRootOverrideResponse({
				mode: "model",
				model_config_id: "model-does-not-exist",
				is_set: true,
			}),
		});
		const { onCreateChat } = renderForm({}, { queryClient, Form: Default });

		await screen.findByRole("combobox", { name: "GPT-4o" });
		await submitMessage("create with missing root model");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).model).toBe(modelID);
	});

	it("submits the organization default model when no root override is set", async () => {
		const queryClient = createModelQueryClient();
		const { onCreateChat } = renderForm({}, { queryClient, Form: Default });

		await screen.findByRole("combobox", { name: "GPT-4o" });
		await submitMessage("create with the default model");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).model).toBe(modelID);
	});

	it("remembers reasoning effort independently per model and persists slider changes", async () => {
		saveReasoningEffortForModel(modelID, "high");
		saveReasoningEffortForModel(claudeModelConfigID, "medium");
		const queryClient = createModelQueryClient({ catalog: effortModelCatalog });
		renderForm(
			{},
			{ queryClient, Form: PersistedReasoningEffortOutranksRootOverride },
		);

		await user().click(screen.getByRole("combobox", { name: "GPT-4o" }));
		expect(await screen.findByRole("slider")).toHaveAttribute(
			"aria-valuenow",
			"4",
		);
		await user().click(
			await screen.findByRole("option", { name: /Claude Sonnet 4/i }),
		);

		await user().keyboard("{Escape}");
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		await user().click(
			screen.getByRole("combobox", { name: "Claude Sonnet 4" }),
		);
		expect(await screen.findByRole("slider")).toHaveAttribute(
			"aria-valuenow",
			"1",
		);
		await user().click(await screen.findByRole("option", { name: /GPT-4o/i }));

		await user().keyboard("{Escape}");
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		await user().click(screen.getByRole("combobox", { name: "GPT-4o" }));
		const restoredSlider = await screen.findByRole("slider");
		expect(restoredSlider).toHaveAttribute("aria-valuenow", "4");
		act(() => restoredSlider.focus());
		await user().keyboard("{ArrowRight}");
		await waitFor(() => {
			expect(getReasoningEffortForModel(modelID)).toBe("xhigh");
		});
		await user().keyboard("{Escape}");
	});

	it("keeps the root override reasoning effort when re-selecting the override model", async () => {
		const queryClient = createModelQueryClient({
			catalog: effortModelCatalog,
			overrides: buildRootOverrideResponse({
				mode: "model",
				model_config_id: modelID,
				reasoning_effort: "high",
			}),
		});
		renderForm(
			{},
			{ queryClient, Form: PersistedReasoningEffortOutranksRootOverride },
		);

		await user().click(screen.getByRole("combobox", { name: "GPT-4o" }));
		await user().click(await screen.findByRole("option", { name: /GPT-4o/i }));
		await user().keyboard("{Escape}");
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		await user().click(screen.getByRole("combobox", { name: "GPT-4o" }));
		expect(await screen.findByRole("slider")).toHaveAttribute(
			"aria-valuenow",
			"4",
		);
		await user().keyboard("{Escape}");
	});
});

describe("AgentCreateForm attachment and organization authorization lifecycle", () => {
	const organization2ModelCatalog: TypesGen.OrganizationChatModelsResponse = {
		...mockModelCatalog,
		models: [
			{
				...MockChatModel,
				id: "model-config-org-2",
				organization_id: MockOrganization2.id,
				model: "gpt-4.1-mini",
				display_name: "GPT 4.1 Mini",
				is_default: true,
			},
		],
	};

	it("preserves restored attachments in state and localStorage when onCreateChat rejects", async () => {
		localStorage.setItem(
			persistedAttachmentsStorageKey,
			JSON.stringify([
				{
					fileId: "persisted-file-1",
					fileName: "photo.png",
					fileType: "image/png",
					lastModified: 1000,
					organizationId: MockDefaultOrganization.id,
				},
			]),
		);
		const onCreateChat = vi
			.fn<FormProps["onCreateChat"]>()
			.mockRejectedValue(new Error("server error"));
		renderForm({ onCreateChat }, { Form: Default });

		await screen.findByLabelText("Remove photo.png");
		await submitMessage("test message");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		await screen.findByLabelText("Remove photo.png");

		const stored = localStorage.getItem(persistedAttachmentsStorageKey);
		expect(stored).not.toBeNull();
		const parsed: Array<{ fileId: string }> = JSON.parse(stored ?? "[]");
		expect(parsed).toHaveLength(1);
		expect(parsed[0]?.fileId).toBe("persisted-file-1");
	});

	it("gates API fetches and file drops while organization authorization is pending, then loads only the permitted organization", async () => {
		dashboard.showOrganizations = true;
		localStorage.setItem(emptyInputStorageKey, "draft message");
		const pendingAuth = createDeferred<Record<string, boolean>>();
		vi.spyOn(API, "getOrganizations").mockResolvedValue([
			MockDefaultOrganization,
			MockOrganization2,
		]);
		vi.spyOn(API, "checkAuthorization").mockImplementation(
			() => pendingAuth.promise,
		);
		const getChatModels = vi
			.spyOn(API.experimental, "getChatModels")
			.mockImplementation(async (organizationId) =>
				organizationId === MockOrganization2.id
					? organization2ModelCatalog
					: { ...mockModelCatalog, models: [] },
			);
		const getMCPServerConfigs = vi
			.spyOn(API.experimental, "getMCPServerConfigs")
			.mockResolvedValue([]);
		const getOverrides = vi
			.spyOn(API.experimental, "getUserChatPersonalModelOverrides")
			.mockResolvedValue(mockPersonalModelOverrides);
		vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
			MockUserPreferenceSettings,
		);
		vi.spyOn(API.experimental, "uploadChatFile").mockResolvedValue({
			id: "uploaded-after-auth",
		});

		renderForm(
			{
				workspaceOptions: [
					{
						...MockWorkspace,
						id: "ws-provisional",
						name: "provisional-workspace",
						organization_id: MockDefaultOrganization.id,
					},
				],
			},
			{
				queryClient: createTestQueryClient(),
				Form: DelayedAuthorizationResolvesPermittedOrganization,
			},
		);

		const sendButton = screen.getByRole("button", { name: "Send" });
		expect(sendButton).toBeDisabled();
		expect(screen.getByRole("button", { name: "More options" })).toBeDisabled();
		expect(getChatModels).not.toHaveBeenCalled();
		expect(getMCPServerConfigs).not.toHaveBeenCalled();
		expect(getOverrides).not.toHaveBeenCalled();
		expect(screen.queryByRole("button", { name: /organization/i })).toBeNull();

		const dropFile = (name: string): boolean => {
			const file = new File(["hello"], name, { type: "text/plain" });
			const event = new Event("drop", { bubbles: true, cancelable: true });
			Object.defineProperty(event, "dataTransfer", {
				value: { files: [file] },
			});
			return screen.getByTestId("chat-composer").dispatchEvent(event);
		};
		expect(dropFile("drop.txt")).toBe(true);
		expect(screen.queryByLabelText("Remove drop.txt")).toBeNull();

		pendingAuth.resolve({
			[MockDefaultOrganization.id]: false,
			[MockOrganization2.id]: true,
		});

		await waitFor(() => expect(sendButton).toBeEnabled());
		expect(getChatModels).toHaveBeenCalledWith(MockOrganization2.id);
		expect(getChatModels).not.toHaveBeenCalledWith(MockDefaultOrganization.id);
		expect(getMCPServerConfigs).toHaveBeenCalledWith(MockOrganization2.id);
		expect(getOverrides).toHaveBeenCalledWith(MockOrganization2.id, "me");

		expect(dropFile("after.txt")).toBe(false);
		await screen.findByLabelText("Remove after.txt");
	});

	it("clears the stored workspace when its organization permission is revoked and later restored", async () => {
		dashboard.showOrganizations = true;
		localStorage.setItem(selectedWorkspaceIdStorageKey, "ws-default-org");
		const permissions: Record<string, boolean> = {
			[MockDefaultOrganization.id]: true,
			[MockOrganization2.id]: true,
		};
		vi.spyOn(API, "getOrganizations").mockResolvedValue([
			MockDefaultOrganization,
			MockOrganization2,
		]);
		vi.spyOn(API, "checkAuthorization").mockImplementation(async () => ({
			...permissions,
		}));
		vi.spyOn(API.experimental, "getChatModels").mockImplementation(
			async (organizationId) =>
				organizationId === MockOrganization2.id
					? organization2ModelCatalog
					: mockModelCatalog,
		);
		vi.spyOn(API.experimental, "getMCPServerConfigs").mockResolvedValue([]);
		vi.spyOn(
			API.experimental,
			"getUserChatPersonalModelOverrides",
		).mockResolvedValue(mockPersonalModelOverrides);
		vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
			MockUserPreferenceSettings,
		);

		const queryClient = createTestQueryClient();
		renderForm(
			{
				workspaceOptions: [
					{
						...MockWorkspace,
						id: "ws-default-org",
						name: "default-workspace",
						organization_id: MockDefaultOrganization.id,
					},
				],
				workspaceCount: 1,
			},
			{ queryClient, Form: WithOrganizationPicker },
		);

		await screen.findByLabelText("Remove workspace default-workspace");

		permissions[MockDefaultOrganization.id] = false;
		await act(async () => {
			await queryClient.invalidateQueries();
		});
		await waitFor(() =>
			expect(
				screen.queryByLabelText("Remove workspace default-workspace"),
			).toBeNull(),
		);

		permissions[MockDefaultOrganization.id] = true;
		await act(async () => {
			await queryClient.invalidateQueries();
		});
		await screen.findByRole("button", {
			name: `Organization: ${MockOrganization2.display_name}`,
		});
		expect(
			screen.queryByLabelText("Remove workspace default-workspace"),
		).toBeNull();
		expect(localStorage.getItem(selectedWorkspaceIdStorageKey)).toBeNull();
	});

	it("disables Send and preserves another organization's attachments when permitted orgs resolve to empty", async () => {
		dashboard.showOrganizations = true;
		localStorage.setItem(
			persistedAttachmentsStorageKey,
			JSON.stringify([
				{
					fileId: "file-other-org",
					fileName: "keep.txt",
					fileType: "text/plain",
					lastModified: 1000,
					organizationId: MockOrganization2.id,
				},
			]),
		);
		vi.spyOn(API, "getOrganizations").mockResolvedValue([
			MockDefaultOrganization,
			MockOrganization2,
		]);
		vi.spyOn(API, "checkAuthorization").mockResolvedValue({
			[MockDefaultOrganization.id]: false,
			[MockOrganization2.id]: false,
		});
		vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
			MockUserPreferenceSettings,
		);

		const { onCreateChat } = renderForm(
			{},
			{ queryClient: createTestQueryClient(), Form: WithOrganizationPicker },
		);

		await screen.findByText(/don't have permission to use Coder Agents/i);
		expect(screen.getByRole("button", { name: "Send" })).toBeDisabled();
		expect(onCreateChat).not.toHaveBeenCalled();
		expect(
			localStorage.getItem(persistedAttachmentsStorageKey) ?? "",
		).toContain("file-other-org");
	});

	it("hides the organization picker and submits the sole permitted organization when permissions resolve to a subset", async () => {
		dashboard.showOrganizations = true;
		vi.spyOn(API, "getOrganizations").mockResolvedValue([
			MockDefaultOrganization,
			MockOrganization2,
		]);
		vi.spyOn(API, "checkAuthorization").mockResolvedValue({
			[MockDefaultOrganization.id]: false,
			[MockOrganization2.id]: true,
		});
		vi.spyOn(API.experimental, "getChatModels").mockImplementation(
			async (organizationId) =>
				organizationId === MockOrganization2.id
					? organization2ModelCatalog
					: mockModelCatalog,
		);
		vi.spyOn(API.experimental, "getMCPServerConfigs").mockResolvedValue([]);
		vi.spyOn(
			API.experimental,
			"getUserChatPersonalModelOverrides",
		).mockResolvedValue(mockPersonalModelOverrides);
		vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
			MockUserPreferenceSettings,
		);

		const { onCreateChat } = renderForm(
			{},
			{
				queryClient: createTestQueryClient(),
				Form: RestrictedMultiOrganizationUser,
			},
		);

		await waitFor(() => {
			expect(screen.queryByTestId("compact-org-selector")).toBeNull();
		});
		await submitMessage("test message");

		await waitFor(() => expect(onCreateChat).toHaveBeenCalledTimes(1));
		expect(submittedOptions(onCreateChat).organizationId).toBe(
			MockOrganization2.id,
		);
	});
});
