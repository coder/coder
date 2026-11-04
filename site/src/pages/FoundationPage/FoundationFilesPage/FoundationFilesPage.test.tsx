import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http, type PathParams } from "msw";
import { API } from "#/api/api";
import type {
	CreateFoundationVersionRequest,
	FoundationVersion,
} from "#/api/typesGenerated";
import { linkToFoundation, linkToFoundationBuild } from "#/modules/navigation";
import { createArchiveFile } from "#/modules/terraformFiles/archive";
import type { MonacoEditorProps } from "#/modules/terraformFiles/MonacoEditor";
import { mockAuthorizationChecks } from "#/testHelpers/authorization";
import {
	MockDefaultOrganization,
	MockFoundation,
	MockFoundationFileTree,
	MockFoundationOlderVersion,
	MockFoundationPlanBuild,
	MockFoundationVersion,
	MockFoundationWithoutVersions,
} from "#/testHelpers/entities";
import { captureFoundationBuildRequests } from "#/testHelpers/foundations";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { getFileText, updateFile } from "#/utils/filetree";
import { TarReader } from "#/utils/tar";
import { createTemplateVersionFileTree } from "#/utils/templateVersion";
import { FoundationLayout } from "../FoundationLayout";
import FoundationFilesPage from "./FoundationFilesPage";

// Monaco is slow to load in tests, and a textarea edits the same value.
vi.mock("#/modules/terraformFiles/MonacoEditor", () => ({
	MonacoEditor: (props: MonacoEditorProps) => (
		<textarea
			aria-label="File content"
			value={props.value}
			readOnly={props.readOnly}
			onChange={(event) => props.onChange?.(event.target.value)}
		/>
	),
}));

const filesPath = `${linkToFoundation(MockDefaultOrganization.name, MockFoundation.name)}/files`;

type RenderFilesPageOptions = {
	search?: string;
	path?: string;
};

const renderFilesPage = ({
	search = "",
	path = filesPath,
}: RenderFilesPageOptions = {}) =>
	renderWithAuth(<FoundationLayout />, {
		route: `${path}${search}`,
		path: "/foundations/:organization/:foundation",
		children: [
			{ path: "files", element: <FoundationFilesPage /> },
			{ path: "versions", element: null },
			{ path: "builds/:buildNumber", element: null },
		],
	});

// jsdom's File has no arrayBuffer().
const readArrayBuffer = (file: File) =>
	new Promise<ArrayBuffer>((resolve, reject) => {
		const reader = new FileReader();
		reader.onload = () => {
			if (reader.result instanceof ArrayBuffer) {
				resolve(reader.result);
			} else {
				reject(new Error("The file was not read as an ArrayBuffer."));
			}
		};
		reader.onerror = () => reject(reader.error);
		reader.readAsArrayBuffer(file);
	});

const serveFoundationFiles = async () => {
	const archive = await readArrayBuffer(
		await createArchiveFile(
			MockFoundationFileTree,
			undefined,
			"foundation.tar",
		),
	);
	server.use(
		http.get("/api/v2/files/:fileId", () => new HttpResponse(archive)),
	);
};

/** Waits for the version's main.tf to open, then returns the editor. */
const findEditor = async (): Promise<HTMLTextAreaElement> => {
	const editor = await screen.findByRole("textbox", { name: "File content" });
	await waitFor(() =>
		expect(editor).toHaveValue(getFileText("main.tf", MockFoundationFileTree)),
	);
	if (!(editor instanceof HTMLTextAreaElement)) {
		throw new Error("The editor is not a textarea.");
	}
	return editor;
};

const nestedOutputsPath = "modules/network/outputs.tf";

const mockSavedVersion: FoundationVersion = {
	...MockFoundationVersion,
	id: "test-foundation-saved-version",
	name: "quiet-lovelace",
	message: "Name the workspaces namespace",
	file_id: "test-foundation-saved-file",
	created_at: "2026-10-03T12:00:00Z",
};

describe("FoundationFilesPage", () => {
	beforeEach(async () => {
		mockAuthorizationChecks(() => true);
		await serveFoundationFiles();
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it("saves the edited files, nested module included, as a new version", async () => {
		const uploadFile = vi
			.spyOn(API, "uploadFile")
			.mockResolvedValue({ hash: mockSavedVersion.file_id });
		const versionRequests: CreateFoundationVersionRequest[] = [];
		server.use(
			http.post<PathParams, CreateFoundationVersionRequest>(
				"/api/experimental/foundations/:foundationId/versions",
				async ({ request }) => {
					versionRequests.push(await request.json());
					return HttpResponse.json(mockSavedVersion, { status: 201 });
				},
			),
			http.get("/api/experimental/foundations/:foundationId/versions", () =>
				HttpResponse.json(
					versionRequests.length > 0
						? [
								mockSavedVersion,
								MockFoundationVersion,
								MockFoundationOlderVersion,
							]
						: [MockFoundationVersion, MockFoundationOlderVersion],
				),
			),
		);
		const user = userEvent.setup();
		const { router } = renderFilesPage();

		const editor = await findEditor();
		await user.type(editor, "# Shared by every workspace.\n");
		const editedMain = editor.value;
		await user.click(screen.getByRole("button", { name: /outputs\.tf$/ }));
		await waitFor(() =>
			expect(editor).toHaveValue(
				getFileText(nestedOutputsPath, MockFoundationFileTree),
			),
		);
		await user.type(editor, "# Read by templates.\n");
		const editedOutputs = editor.value;

		await user.click(screen.getByRole("button", { name: "Save…" }));
		const dialog = await screen.findByRole("dialog");
		await user.type(
			within(dialog).getByLabelText("Message (optional)"),
			mockSavedVersion.message,
		);
		await user.click(within(dialog).getByRole("button", { name: "Save" }));

		await waitFor(() =>
			expect(
				new URLSearchParams(router.state.location.search).get("version"),
			).toBe(mockSavedVersion.name),
		);
		expect(versionRequests).toEqual([
			{ file_id: mockSavedVersion.file_id, message: mockSavedVersion.message },
		]);
		expect(uploadFile).toHaveBeenCalledTimes(1);
		const archive = new TarReader();
		await archive.readFile(await readArrayBuffer(uploadFile.mock.calls[0][0]));
		expect(createTemplateVersionFileTree(archive)).toEqual(
			updateFile(
				"main.tf",
				editedMain,
				updateFile(nestedOutputsPath, editedOutputs, MockFoundationFileTree),
			),
		);
		await waitFor(() =>
			expect(screen.getByRole("button", { name: "Save…" })).toHaveFocus(),
		);
	});

	it("keeps the edits when the server rejects the files", async () => {
		const message =
			"Invalid foundation archive: terraform.tfstate: archives must not contain Terraform state files, since Coder manages state for foundations.";
		server.use(
			http.post("/api/experimental/foundations/:foundationId/versions", () =>
				HttpResponse.json(
					{
						message,
						validations: [{ field: "file_id", detail: message }],
					},
					{ status: 400 },
				),
			),
		);
		const user = userEvent.setup();
		const { router } = renderFilesPage();

		const editor = await findEditor();
		await user.type(editor, "# Shared by every workspace.\n");
		const edited = editor.value;
		await user.click(screen.getByRole("button", { name: "Save…" }));
		await user.click(
			within(await screen.findByRole("dialog")).getByRole("button", {
				name: "Save",
			}),
		);

		await screen.findByText(message);
		expect(editor).toHaveValue(edited);
		expect(
			new URLSearchParams(router.state.location.search).get("version"),
		).toBe(MockFoundationVersion.name);
	});

	it("plans the displayed version and opens the Plan", async () => {
		const requests = captureFoundationBuildRequests(MockFoundationPlanBuild);
		const user = userEvent.setup();
		const { router } = renderFilesPage({
			search: `?version=${MockFoundationOlderVersion.name}`,
		});

		await findEditor();
		await user.click(screen.getByRole("button", { name: "Plan this version" }));

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				linkToFoundationBuild(
					MockDefaultOrganization.name,
					MockFoundation.name,
					MockFoundationPlanBuild.build_number,
				),
			),
		);
		expect(requests).toEqual([
			{ action: "plan", version_id: MockFoundationOlderVersion.id },
		]);
	});

	it("opens the Apply dialog for the displayed version", async () => {
		const getImpact = vi.spyOn(API.experimental, "getFoundationImpact");
		const user = userEvent.setup();
		renderFilesPage({ search: `?version=${MockFoundationOlderVersion.name}` });

		await findEditor();
		await user.click(
			screen.getByRole("button", { name: "Apply this version…" }),
		);

		await waitFor(() =>
			expect(getImpact).toHaveBeenCalledWith(
				MockFoundation.id,
				"apply",
				MockFoundationOlderVersion.id,
			),
		);
	});

	// The ReadOnly story captures that there is no Save button.
	it("leaves nothing to save for users who cannot update the foundation", async () => {
		mockAuthorizationChecks((check) => check.action !== "update");
		const confirm = vi.fn(() => false);
		vi.stubGlobal("confirm", confirm);
		const user = userEvent.setup();
		const { router } = renderFilesPage();

		const editor = await findEditor();
		await user.type(editor, "# Shared by every workspace.\n");
		expect(editor).toHaveValue(getFileText("main.tf", MockFoundationFileTree));
		await user.click(screen.getByRole("link", { name: "Versions" }));

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`${linkToFoundation(MockDefaultOrganization.name, MockFoundation.name)}/versions`,
			),
		);
		expect(confirm).not.toHaveBeenCalled();
	});

	it("asks for unsaved changes to be saved before planning", async () => {
		const requests = captureFoundationBuildRequests(MockFoundationPlanBuild);
		const user = userEvent.setup();
		const { router } = renderFilesPage();

		const editor = await findEditor();
		await user.type(editor, "# Shared by every workspace.\n");
		const planButton = screen.getByRole("button", {
			name: "Plan this version",
		});
		await user.click(planButton);

		expect(requests).toEqual([]);
		expect(router.state.location.pathname).toBe(filesPath);
		expect(planButton).toHaveAccessibleDescription(
			"Save your changes before you plan.",
		);
	});

	// The Files tab opens the latest version, so it leaves the older one.
	it.each(["Versions", "Files"])(
		"asks before the %s tab leaves unsaved changes",
		async (tab) => {
			const confirm = vi.fn(() => false);
			vi.stubGlobal("confirm", confirm);
			const user = userEvent.setup();
			const { router } = renderFilesPage({
				search: `?version=${MockFoundationOlderVersion.name}`,
			});

			const editor = await findEditor();
			await user.type(editor, "# Shared by every workspace.\n");
			const { pathname, search } = router.state.location;
			await user.click(screen.getByRole("link", { name: tab }));

			await waitFor(() => expect(confirm).toHaveBeenCalledTimes(1));
			expect(router.state.location).toMatchObject({ pathname, search });
		},
	);

	it("saves the first version of a foundation without versions", async () => {
		const mockFirstVersion: FoundationVersion = {
			...mockSavedVersion,
			foundation_id: MockFoundationWithoutVersions.id,
			message: "",
		};
		const versionRequests: CreateFoundationVersionRequest[] = [];
		const currentFoundation = () =>
			versionRequests.length > 0
				? {
						...MockFoundationWithoutVersions,
						latest_version_id: mockFirstVersion.id,
					}
				: MockFoundationWithoutVersions;
		server.use(
			http.get(
				"/api/experimental/organizations/:organization/foundations",
				() => HttpResponse.json([currentFoundation()]),
			),
			http.get("/api/experimental/foundations/:foundationId", () =>
				HttpResponse.json(currentFoundation()),
			),
			http.get("/api/experimental/foundations/:foundationId/versions", () =>
				HttpResponse.json(versionRequests.length > 0 ? [mockFirstVersion] : []),
			),
			http.post<PathParams, CreateFoundationVersionRequest>(
				"/api/experimental/foundations/:foundationId/versions",
				async ({ request }) => {
					versionRequests.push(await request.json());
					return HttpResponse.json(mockFirstVersion, { status: 201 });
				},
			),
		);
		const uploadFile = vi
			.spyOn(API, "uploadFile")
			.mockResolvedValue({ hash: mockFirstVersion.file_id });
		const user = userEvent.setup();
		const { router } = renderFilesPage({
			path: `${linkToFoundation(MockDefaultOrganization.name, MockFoundationWithoutVersions.name)}/files`,
		});

		await user.click(
			await screen.findByRole("button", { name: "Create File" }),
		);
		const createDialog = await screen.findByRole("dialog");
		await user.type(
			within(createDialog).getByLabelText("File Path"),
			"main.tf",
		);
		await user.click(
			within(createDialog).getByRole("button", { name: "Create" }),
		);
		await user.type(
			await screen.findByRole("textbox", { name: "File content" }),
			"# Network policies\n",
		);
		await user.click(screen.getByRole("button", { name: "Save…" }));
		await user.click(
			within(await screen.findByRole("dialog")).getByRole("button", {
				name: "Save",
			}),
		);

		await waitFor(() =>
			expect(
				new URLSearchParams(router.state.location.search).get("version"),
			).toBe(mockFirstVersion.name),
		);
		expect(versionRequests).toEqual([
			{ file_id: mockFirstVersion.file_id, message: "" },
		]);
		const archive = new TarReader();
		await archive.readFile(await readArrayBuffer(uploadFile.mock.calls[0][0]));
		expect(createTemplateVersionFileTree(archive)).toEqual({
			"main.tf": "# Network policies\n",
		});
	});
});
