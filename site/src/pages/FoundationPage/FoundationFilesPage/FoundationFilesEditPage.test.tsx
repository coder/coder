import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { API } from "#/api/api";
import { foundationKey, foundationVersionKey } from "#/api/queries/foundations";
import type { Foundation, FoundationVersion } from "#/api/typesGenerated";
import type { MonacoEditorProps } from "#/modules/templates/MonacoEditor/MonacoEditor";
import { createDeferred } from "#/testHelpers/deferred";
import { MockOrganization, mockAxiosError } from "#/testHelpers/entities";
import {
	foundationRoutePath,
	MockFoundation,
	MockFoundationFiles,
	MockFoundationFirstVersion,
	MockFoundationPermissions,
	MockFoundationVersion,
	MockFoundationWithoutVersion,
} from "#/testHelpers/foundations";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { TarReader, TarWriter } from "#/utils/tar";
import FoundationLayout from "../FoundationLayout";
import FoundationFilesEditPage from "./FoundationFilesEditPage";

// Monaco does not run in jsdom.
vi.mock("#/modules/templates/MonacoEditor/MonacoEditor", () => ({
	MonacoEditor: (props: MonacoEditorProps) => (
		<textarea
			aria-label={props.path}
			value={props.value}
			onChange={(event) => props.onChange?.(event.target.value)}
		/>
	),
}));

const organization = MockOrganization.name;
const name = MockFoundation.name;

const mockNewVersion: FoundationVersion = {
	...MockFoundationVersion,
	id: "test-foundation-version-3",
	version_number: 3,
	name: "calm-noether",
	file_id: "new-file",
};

// Bytes that are not UTF-8, so their text form does not hold them.
const mockLogo = new Uint8Array([
	0x89, 0x50, 0x4e, 0x47, 0xff, 0xfe, 0x00, 0x81,
]);

const mockLogoMode = 0o600;

const mockArchive = async () => {
	const tar = new TarWriter();
	for (const [path, content] of Object.entries(MockFoundationFiles)) {
		tar.addFile(path, content);
	}
	tar.addFile("logo.png", mockLogo, { mode: mockLogoMode });
	await tar.write();
	return tar.buffer;
};

// jsdom's File has no arrayBuffer().
const readFile = (file: Blob) =>
	new Promise<Uint8Array>((resolve) => {
		const reader = new FileReader();
		reader.onload = () => {
			if (reader.result && typeof reader.result !== "string") {
				resolve(new Uint8Array(reader.result));
			}
		};
		reader.readAsArrayBuffer(file);
	});

const renderEditor = (
	foundation: Foundation = MockFoundation,
	route = `/foundations/${organization}/${name}/files/edit`,
) => {
	server.use(
		http.get(foundationRoutePath, () => HttpResponse.json(foundation)),
		http.get(`${foundationRoutePath}/versions`, () =>
			HttpResponse.json([MockFoundationVersion, MockFoundationFirstVersion]),
		),
		http.get(`${foundationRoutePath}/versions/:version`, ({ params }) =>
			HttpResponse.json(
				[
					mockNewVersion,
					MockFoundationVersion,
					MockFoundationFirstVersion,
				].find(
					(version) =>
						version.name === params.version || version.id === params.version,
				),
			),
		),
		http.get("/api/v2/files/:fileId", async () =>
			HttpResponse.arrayBuffer(await mockArchive()),
		),
	);
	return renderWithAuth(<FoundationLayout />, {
		route,
		path: "/foundations/:organization/:foundation",
		children: [
			{ path: "files", element: <div>Files</div> },
			{ path: "files/edit", element: <FoundationFilesEditPage /> },
			{ path: "settings", element: <div>Settings</div> },
		],
	});
};

const saveVersion = async (
	user: ReturnType<typeof userEvent.setup>,
	versionName: string,
) => {
	await user.click(screen.getByRole("button", { name: "Save version" }));
	const dialog = await screen.findByRole("dialog");
	await user.type(within(dialog).getByLabelText("Name"), versionName);
	await user.type(
		within(dialog).getByLabelText("Message"),
		"Allow egress to the mirror",
	);
	await user.click(within(dialog).getByRole("button", { name: "Save" }));
	return dialog;
};

describe("FoundationFilesEditPage", () => {
	beforeEach(() => {
		server.use(
			http.post("/api/v2/authcheck", async () =>
				HttpResponse.json(MockFoundationPermissions),
			),
		);
	});

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("uploads the edited files and pushes them as a version", async () => {
		const user = userEvent.setup();
		const uploadFile = vi
			.spyOn(API, "uploadFile")
			.mockResolvedValue({ hash: "new-file" });
		const push = createDeferred<FoundationVersion>();
		const createFoundationVersion = vi
			.spyOn(API.experimental, "createFoundationVersion")
			.mockReturnValue(push.promise);
		const { router } = renderEditor();

		await user.type(
			await screen.findByRole("textbox", { name: "main.tf" }),
			"# mirror",
		);
		await saveVersion(user, mockNewVersion.name);
		await waitFor(() => expect(createFoundationVersion).toHaveBeenCalled());
		push.resolve(mockNewVersion);

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/foundations/${organization}/${name}/files`,
			),
		);
		expect(router.state.location.search).toBe(
			`?version=${mockNewVersion.name}`,
		);
		expect(createFoundationVersion).toHaveBeenCalledWith(organization, name, {
			name: mockNewVersion.name,
			message: "Allow egress to the mirror",
			file_id: "new-file",
		});
		const archive = new TarReader();
		await archive.readFile(await readFile(uploadFile.mock.calls[0][0]));
		expect(archive.fileInfo.map((file) => file.name)).toEqual([
			"logo.png",
			"main.tf",
			"outputs.tf",
		]);
		expect(archive.getTextFile("main.tf")).toBe(
			`${MockFoundationFiles["main.tf"]}# mirror`,
		);
		expect(archive.getTextFile("outputs.tf")).toBe(
			MockFoundationFiles["outputs.tf"],
		);
		expect(archive.getFileData("logo.png")).toEqual(mockLogo);
	});

	it("keeps the bytes and mode of a binary file it moves", async () => {
		const user = userEvent.setup();
		const uploadFile = vi
			.spyOn(API, "uploadFile")
			.mockResolvedValue({ hash: "new-file" });
		vi.spyOn(API.experimental, "createFoundationVersion").mockResolvedValue(
			mockNewVersion,
		);
		renderEditor();

		const logo = await screen.findByRole("button", { name: "logo.png" });
		if (!logo.parentElement) {
			throw new Error("the file has no row");
		}
		await user.click(
			within(logo.parentElement).getByRole("button", { name: "File actions" }),
		);
		await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
		const renameDialog = await screen.findByRole("dialog", {
			name: "Rename file",
		});
		await user.type(
			within(renameDialog).getByLabelText("File path"),
			"img/logo.png",
		);
		await user.click(
			within(renameDialog).getByRole("button", { name: "Rename" }),
		);
		await saveVersion(user, mockNewVersion.name);

		await waitFor(() => expect(uploadFile).toHaveBeenCalled());
		const archive = new TarReader();
		await archive.readFile(await readFile(uploadFile.mock.calls[0][0]));
		expect(archive.getFileData("img/logo.png")).toEqual(mockLogo);
		expect(
			archive.fileInfo.find((file) => file.name === "img/logo.png")?.mode,
		).toBe(mockLogoMode);
	});

	it("keeps the edits when a read of the version fails", async () => {
		const user = userEvent.setup();
		const uploadFile = vi
			.spyOn(API, "uploadFile")
			.mockResolvedValue({ hash: "new-file" });
		vi.spyOn(API.experimental, "createFoundationVersion").mockResolvedValue(
			mockNewVersion,
		);
		const { queryClient } = renderEditor();

		await user.type(
			await screen.findByRole("textbox", { name: "main.tf" }),
			"# mirror",
		);
		server.use(
			http.get(`${foundationRoutePath}/versions/:version`, () =>
				HttpResponse.json({ message: "Unable to read." }, { status: 500 }),
			),
		);
		await queryClient.refetchQueries({
			queryKey: foundationVersionKey(
				organization,
				name,
				MockFoundationVersion.name,
			),
		});
		await screen.findByText("Unable to read.");
		await saveVersion(user, mockNewVersion.name);

		await waitFor(() => expect(uploadFile).toHaveBeenCalled());
		const archive = new TarReader();
		await archive.readFile(await readFile(uploadFile.mock.calls[0][0]));
		expect(archive.getTextFile("main.tf")).toBe(
			`${MockFoundationFiles["main.tf"]}# mirror`,
		);
	});

	it.each([
		{
			editor: "the editor of the first version",
			opened: MockFoundationWithoutVersion,
			edited: "# mirror",
			search: "",
		},
		{
			editor: "the editor of a version",
			opened: MockFoundation,
			edited: `${MockFoundationFiles["main.tf"]}# mirror`,
			search: `?version=${MockFoundationVersion.name}`,
		},
	])(
		"keeps the edits in $editor when another version is pushed",
		async ({ opened, edited, search }) => {
			const user = userEvent.setup();
			const { router, queryClient } = renderEditor(opened);

			await user.type(
				await screen.findByRole("textbox", { name: "main.tf" }),
				"# mirror",
			);
			server.use(
				http.get(foundationRoutePath, () =>
					HttpResponse.json({
						...MockFoundation,
						latest_version_id: mockNewVersion.id,
					}),
				),
			);
			await queryClient.refetchQueries({
				queryKey: foundationKey(organization, name),
				exact: true,
			});

			await screen.findByText(
				"A new version was pushed after this editor opened.",
			);
			expect(screen.getByRole("textbox", { name: "main.tf" })).toHaveValue(
				edited,
			);
			expect(router.state.location.search).toBe(search);
		},
	);

	it("keeps the dialog open after a refused push", async () => {
		const user = userEvent.setup();
		const uploadFile = vi
			.spyOn(API, "uploadFile")
			.mockResolvedValue({ hash: "new-file" });
		const createFoundationVersion = vi
			.spyOn(API.experimental, "createFoundationVersion")
			.mockRejectedValue(
				mockAxiosError({
					status: 409,
					message: "The version name is taken.",
				}),
			);
		// Nothing is edited, so the unsaved-changes prompt holds no move.
		const { router } = renderEditor(MockFoundationWithoutVersion);

		await screen.findByRole("textbox", { name: "main.tf" });
		const dialog = await saveVersion(user, MockFoundationVersion.name);

		await within(dialog).findByText("The version name is taken.");
		expect(router.state.location.pathname).toBe(
			`/foundations/${organization}/${name}/files/edit`,
		);
		expect(uploadFile).toHaveBeenCalledTimes(1);
		expect(createFoundationVersion).toHaveBeenCalledTimes(1);
	});

	it("holds a move to another tab while there are unsaved edits", async () => {
		const user = userEvent.setup();
		const { router } = renderEditor();

		await user.type(
			await screen.findByRole("textbox", { name: "main.tf" }),
			"# mirror",
		);
		await user.click(screen.getByRole("link", { name: "Settings" }));

		const dialog = await screen.findByRole("dialog", {
			name: "Unsaved changes",
		});
		expect(router.state.location.pathname).toBe(
			`/foundations/${organization}/${name}/files/edit`,
		);
		await user.click(within(dialog).getByRole("button", { name: "Leave" }));
		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/foundations/${organization}/${name}/settings`,
			),
		);
	});

	it("holds a move back to another version while there are unsaved edits", async () => {
		const user = userEvent.setup();
		const { router } = renderEditor(
			MockFoundation,
			`/foundations/${organization}/${name}/files`,
		);
		await act(() =>
			router.navigate(`/foundations/${organization}/${name}/files/edit`),
		);

		await user.click(await screen.findByRole("combobox", { name: "Version" }));
		await user.click(
			await screen.findByRole("option", {
				name: MockFoundationFirstVersion.name,
			}),
		);
		await waitFor(() =>
			expect(
				screen.getByRole("combobox", { name: "Version" }),
			).toHaveTextContent(MockFoundationFirstVersion.name),
		);
		await user.type(
			screen.getByRole("textbox", { name: "main.tf" }),
			"# mirror",
		);
		await act(() => router.navigate(-1));

		await screen.findByRole("dialog", { name: "Unsaved changes" });
		expect(router.state.location.search).toBe(
			`?version=${MockFoundationFirstVersion.name}`,
		);
	});
});
