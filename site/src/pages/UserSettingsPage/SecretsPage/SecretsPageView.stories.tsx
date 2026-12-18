import type { Meta, StoryObj } from "@storybook/react-vite";
import dayjs, { type Dayjs } from "dayjs";
import { expect, fn, spyOn, userEvent, waitFor, within } from "storybook/test";
import {
	type CreateUserSecretRequest,
	type ImportUserSecretsRequest,
	MaxSecretsFileBytes,
	type UpdateUserSecretRequest,
	type UserSecret,
} from "#/api/typesGenerated";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockDisabledFileOnlyUserSecret,
	MockImportedUserSecrets,
	MockUserSecrets,
	mockApiError,
} from "#/testHelpers/entities";
import { SecretsPageView } from "./SecretsPageView";

const visibleSecrets = MockUserSecrets.slice(0, 4);
const PLACEHOLDER_INPUT = "placeholder input";

const meta: Meta<typeof SecretsPageView> = {
	title: "pages/UserSettingsPage/SecretsPageView",
	component: SecretsPageView,
	// Keep plays excluded until they settle on a stable frame for Pixel.
	parameters: { pixel: { exclude: true } },
	beforeEach: () => {
		// Keep relative dates stable without freezing browser interaction timers.
		const now = dayjs("2026-05-10T12:00:00Z");
		const fromNow = spyOn<Dayjs, "fromNow">(dayjs.prototype, "fromNow");
		fromNow.mockImplementation(function (this: Dayjs, withoutSuffix) {
			return this.from(now, withoutSuffix);
		});
		return () => fromNow.mockRestore();
	},
	args: {
		secrets: visibleSecrets,
		filePathEnabled: true,
		isLoading: false,
		hasLoaded: true,
		isCreating: false,
		isUpdating: false,
		isDeleting: false,
		onCreateSecret: fn(),
		onUpdateSecret: fn(),
		onImportSecrets: fn(),
		onDeleteSecret: fn(),
		onToggleSecretEnabled: fn(),
	},
};

export default meta;
type Story = StoryObj<typeof SecretsPageView>;

type UpdateSecretMock = ReturnType<
	typeof fn<
		(name: string, request: UpdateUserSecretRequest) => Promise<UserSecret>
	>
>;

const waitForDialogToClose = async (body: ReturnType<typeof within>) => {
	await waitFor(() => {
		expect(body.queryByRole("dialog")).not.toBeInTheDocument();
	});
};

const uploadImportFile = async (canvasElement: HTMLElement, file: File) => {
	const user = userEvent.setup({ applyAccept: false });
	const canvas = within(canvasElement);
	const body = within(canvasElement.ownerDocument.body);
	await user.click(canvas.getByRole("button", { name: "Add secret" }));
	const dialog = within(await body.findByRole("dialog"));
	await user.upload(dialog.getByTestId("file-upload"), file);
	return { user, dialog, body };
};

const expectNoValueField = (body: ReturnType<typeof within>) => {
	expect(body.queryByLabelText("Value")).not.toBeInTheDocument();
};

const createSecretFromRequest = (
	request: CreateUserSecretRequest,
): UserSecret => ({
	id: `created-${request.name}`,
	name: request.name,
	description: request.description ?? "",
	env_name: request.env_name ?? "",
	file_path: request.file_path ?? "",
	enabled: request.enabled ?? true,
	created_at: "2026-05-04T00:00:00Z",
	updated_at: "2026-05-04T00:00:00Z",
});

const findVisibleSecretByName = (name: string): UserSecret => {
	const secret = visibleSecrets.find((secret) => secret.name === name);
	if (!secret) {
		throw new Error(`No visible secret named ${name}`);
	}
	return secret;
};

export const Loaded: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await expect(
			canvas.getByRole("table", { name: "User secrets" }),
		).toBeInTheDocument();
		await expect(canvas.getByText("env var")).toBeInTheDocument();
		await expect(canvas.getByText("file")).toBeInTheDocument();
		await expect(canvas.getByText("env var + file")).toBeInTheDocument();
		await expect(canvas.getByText("not injected")).toBeInTheDocument();

		const docsLink = canvas.getByRole("link", { name: /View docs/ });
		await expect(docsLink).toHaveAttribute(
			"href",
			expect.stringContaining("/workspaces/user-secrets"),
		);
	},
};

export const Empty: Story = {
	args: {
		secrets: [],
	},
};

const pixelCapture = { pixel: { exclude: false } };

export const Loading: Story = {
	parameters: pixelCapture,
	args: {
		secrets: [],
		isLoading: true,
		hasLoaded: false,
	},
};

export const ListLoadError: Story = {
	parameters: pixelCapture,
	args: {
		secrets: [],
		hasLoaded: true,
		getSecretsError: mockApiError({
			message: "Failed to load secrets.",
		}),
	},
};

export const AddDialogOpened: Story = {
	play: async ({ canvasElement }) => {
		const user = userEvent.setup();
		const canvas = within(canvasElement);
		const body = within(canvasElement.ownerDocument.body);

		await user.click(canvas.getByRole("button", { name: "Add secret" }));
		const dialog = await body.findByRole("dialog");
		const dialogView = within(dialog);
		await expect(
			dialogView.getByRole("heading", { name: "Add secret" }),
		).toBeInTheDocument();
		await expect(dialogView.getByLabelText("Name")).toBeRequired();
		await expect(dialogView.getByLabelText("Name")).toHaveAttribute(
			"placeholder",
			"Secret name",
		);
		await expect(dialogView.getByLabelText("Value")).toBeRequired();
		await expect(dialogView.getByLabelText("Value")).toHaveAttribute(
			"placeholder",
			"Enter secret value",
		);
	},
};

export const AddDialogDuplicateEnvValidationError: Story = {
	args: {
		onCreateSecret: async () => {
			throw mockApiError({
				message: "Validation failed.",
				validations: [
					{
						field: "env_name",
						detail: "Variable already in use. Edit existing variable.",
					},
				],
			});
		},
	},
	play: async ({ canvasElement }) => {
		const user = userEvent.setup();
		const canvas = within(canvasElement);
		const body = within(canvasElement.ownerDocument.body);

		await user.click(canvas.getByRole("button", { name: "Add secret" }));
		const dialog = within(await body.findByRole("dialog"));
		await user.type(dialog.getByLabelText("Name"), "duplicate-env");
		await user.type(
			dialog.getByLabelText("Environment variable"),
			"SERVICE_API_KEY",
		);
		await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
		const saveButton = dialog.getByRole("button", { name: "Save" });
		await waitFor(() => expect(saveButton).toBeEnabled());
		await user.click(saveButton);

		await expect(
			await dialog.findByText(
				"Variable already in use. Edit existing variable.",
			),
		).toBeVisible();
		await user.click(dialog.getByRole("button", { name: "Cancel" }));
		await waitForDialogToClose(body);
	},
};

const pixelCapture = { pixel: { exclude: false } };

export const EditDialogOpened: Story = {
	parameters: pixelCapture,
	play: async ({ canvasElement }) => {
		const user = userEvent.setup();
		const canvas = within(canvasElement);
		const body = within(canvasElement.ownerDocument.body);
		const secret = visibleSecrets[2] as UserSecret;

		await user.click(
			canvas.getByRole("button", {
				name: `Open secret actions for ${secret.name}`,
			}),
		);
		await user.click(
			await body.findByRole("menuitem", { name: "Edit secret" }),
		);
		await body.findByRole("dialog");
	},
};

export const EditSecretMutationErrorDisplay: Story = {
	args: {
		onUpdateSecret: fn<
			(name: string, request: UpdateUserSecretRequest) => Promise<UserSecret>
		>(async () => {
			throw mockApiError({ message: "Failed to update secret." });
		}),
	},
	play: async ({ canvasElement, args }) => {
		const onUpdateSecret = args.onUpdateSecret as UpdateSecretMock;
		onUpdateSecret.mockClear();
		const user = userEvent.setup();
		const canvas = within(canvasElement);
		const body = within(canvasElement.ownerDocument.body);
		const secret = visibleSecrets[0] as UserSecret;

		await user.click(
			canvas.getByRole("button", {
				name: `Open secret actions for ${secret.name}`,
			}),
		);
		await user.click(
			await body.findByRole("menuitem", { name: "Edit secret" }),
		);

		const dialog = within(await body.findByRole("dialog"));
		const description = dialog.getByLabelText("Description");
		const value = dialog.getByLabelText("Value");
		await user.clear(description);
		await user.type(description, "Updated example description");
		await user.type(value, PLACEHOLDER_INPUT);
		await user.click(dialog.getByRole("button", { name: "Update" }));

		await waitFor(() => expect(onUpdateSecret).toHaveBeenCalledTimes(1));
		await expect(
			await dialog.findByText("Failed to update secret."),
		).toBeVisible();
		await expect(
			dialog.getByRole("heading", { name: "Edit secret" }),
		).toBeVisible();
		await expect(description).toHaveValue("Updated example description");
		await expect(value).toHaveValue(PLACEHOLDER_INPUT);
		await user.click(dialog.getByRole("button", { name: "Cancel" }));
		await waitForDialogToClose(body);
	},
};

export const KebabActionsAndDeleteConfirmation: Story = {
	play: async ({ canvasElement }) => {
		const user = userEvent.setup();
		const canvas = within(canvasElement);
		const body = within(canvasElement.ownerDocument.body);
		const secret = visibleSecrets[0] as UserSecret;

		await user.click(
			canvas.getByRole("button", {
				name: `Open secret actions for ${secret.name}`,
			}),
		);
		await expect(
			await body.findByRole("menuitem", { name: "Edit secret" }),
		).toBeInTheDocument();
		await user.click(body.getByRole("menuitem", { name: "Delete" }));

		const dialog = await body.findByRole("dialog");
		const dialogView = within(dialog);
		await expect(
			dialogView.getByRole("heading", { name: "Delete secret" }),
		).toBeInTheDocument();
		await user.click(dialogView.getByRole("button", { name: "Cancel" }));
		await waitForDialogToClose(body);
	},
};

export const DeleteAndCancel: Story = {
	play: async ({ canvasElement }) => {
		const user = userEvent.setup();
		const canvas = within(canvasElement);
		const body = within(canvasElement.ownerDocument.body);
		const secret = visibleSecrets[0] as UserSecret;
		const trigger = canvas.getByRole("button", {
			name: `Open secret actions for ${secret.name}`,
		});

		await user.click(trigger);
		await user.click(await body.findByRole("menuitem", { name: "Delete" }));
		await user.click(await body.findByRole("button", { name: "Cancel" }));

		await waitFor(() => expect(trigger).toHaveFocus());
	},
};

export const CreateMutationErrorDisplay: Story = {
	args: {
		onCreateSecret: async () => {
			throw mockApiError({
				message:
					"A secret with that name, environment variable, or file path already exists.",
			});
		},
	},
	play: async ({ canvasElement }) => {
		const user = userEvent.setup();
		const canvas = within(canvasElement);
		const body = within(canvasElement.ownerDocument.body);

		await user.click(canvas.getByRole("button", { name: "Add secret" }));
		const dialog = within(await body.findByRole("dialog"));
		await user.type(dialog.getByLabelText("Name"), "conflict-secret");
		await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
		await user.click(dialog.getByRole("button", { name: "Save" }));

		await expect(
			await dialog.findByText(
				"A secret with that name, environment variable, or file path already exists.",
			),
		).toBeVisible();
		await user.click(dialog.getByRole("button", { name: "Cancel" }));
		await waitForDialogToClose(body);
		expectNoValueField(body);
	},
};

const importSecretsValidationError = fn<
	(request: ImportUserSecretsRequest) => Promise<UserSecret[]>
>(async () => {
	throw mockApiError({
		message: "Validation failed.",
		validations: [
			{
				field: "secrets[1].value",
				detail: "Value is required.",
			},
		],
	});
});

export const ImportSecretsValidationError: Story = {
	parameters: pixelCapture,
	args: {
		onImportSecrets: importSecretsValidationError,
	},
	beforeEach: () => {
		importSecretsValidationError.mockClear();
	},
	play: async ({ canvasElement }) => {
		const { dialog } = await uploadImportFile(
			canvasElement,
			new File(["A=1\nB="], "secrets.env", { type: "text/plain" }),
		);

		await dialog.findByText("secrets[1].value");
	},
};

const importSecretsUnsupportedFile = fn<
	(request: ImportUserSecretsRequest) => Promise<UserSecret[]>
>(async () => MockImportedUserSecrets);

export const ImportSecretsUnsupportedFile: Story = {
	parameters: pixelCapture,
	args: {
		onImportSecrets: importSecretsUnsupportedFile,
	},
	beforeEach: () => {
		importSecretsUnsupportedFile.mockClear();
	},
	play: async ({ canvasElement }) => {
		const user = userEvent.setup();
		const canvas = within(canvasElement);
		const body = within(canvasElement.ownerDocument.body);
		await user.click(canvas.getByRole("button", { name: "Add secret" }));
		const dialog = within(await body.findByRole("dialog"));
		const dropZone = dialog.getByRole("button", {
			name: /Import secrets from a file/,
		});
		const dataTransfer = new DataTransfer();
		dataTransfer.items.add(
			new File(["not a secret"], "bad.txt", { type: "text/plain" }),
		);
		dropZone.dispatchEvent(
			new DragEvent("drop", {
				bubbles: true,
				cancelable: true,
				dataTransfer,
			}),
		);

		await dialog.findByText(
			"Unsupported file type. Import a .env, .json, .yaml, or .yml file.",
		);
	},
};

const importSecretsTooLarge = fn<
	(request: ImportUserSecretsRequest) => Promise<UserSecret[]>
>(async () => MockImportedUserSecrets);

export const ImportSecretsTooLarge: Story = {
	parameters: pixelCapture,
	args: {
		onImportSecrets: importSecretsTooLarge,
	},
	beforeEach: () => {
		importSecretsTooLarge.mockClear();
	},
	play: async ({ canvasElement }) => {
		const { dialog } = await uploadImportFile(
			canvasElement,
			new File([new Uint8Array(MaxSecretsFileBytes + 1)], "too-large.env"),
		);

		await dialog.findByText(
			"File is too large. Import a file of 1 MiB or smaller.",
		);
	},
};

const importSecretsParseError = fn<
	(request: ImportUserSecretsRequest) => Promise<UserSecret[]>
>(async () => {
	throw mockApiError({
		message: "Failed to parse secrets file.",
		detail: "Line 2 must contain KEY=VALUE.",
	});
});

export const ImportSecretsParseError: Story = {
	parameters: pixelCapture,
	args: {
		onImportSecrets: importSecretsParseError,
	},
	beforeEach: () => {
		importSecretsParseError.mockClear();
	},
	play: async ({ canvasElement }) => {
		const { dialog } = await uploadImportFile(
			canvasElement,
			new File(["GOOD=1\nbad line"], "secrets.env"),
		);

		await dialog.findByText("Failed to parse secrets file.");
	},
};

export const ImportSecretsFileReadError: Story = {
	parameters: pixelCapture,
	beforeEach: () => {
		const readAsText = spyOn(FileReader.prototype, "readAsText");
		readAsText.mockImplementation(function (this: FileReader) {
			this.dispatchEvent(new ProgressEvent("error"));
		});
		return () => readAsText.mockRestore();
	},
	play: async ({ canvasElement }) => {
		const { dialog } = await uploadImportFile(
			canvasElement,
			new File(["A=1"], "secrets.env"),
		);

		await dialog.findByText("Failed to read the selected file.");
	},
};

const pendingImport = createDeferred<UserSecret[]>();
const importSecretsPending = fn<
	(request: ImportUserSecretsRequest) => Promise<UserSecret[]>
>(() => pendingImport.promise);

export const ImportSecretsPending: Story = {
	args: {
		onImportSecrets: importSecretsPending,
	},
	beforeEach: () => {
		importSecretsPending.mockClear();
	},
	play: async ({ canvasElement }) => {
		const user = userEvent.setup();
		const canvas = within(canvasElement);
		const body = within(canvasElement.ownerDocument.body);
		await user.click(canvas.getByRole("button", { name: "Add secret" }));
		const dialog = within(await body.findByRole("dialog"));
		const input = dialog.getByTestId("file-upload");
		await user.upload(input, new File(["A=1"], "secrets.env"));

		await waitFor(() => expect(importSecretsPending).toHaveBeenCalledTimes(1));
		expect(dialog.getByRole("button", { name: "Cancel" })).toBeDisabled();
		expect(dialog.getByRole("button", { name: "Save" })).toBeDisabled();
		expect(input).toBeDisabled();
		await user.upload(input, new File(["B=2"], "second.env"));
		expect(importSecretsPending).toHaveBeenCalledTimes(1);
	},
};

const fileOnlySecret = findVisibleSecretByName("config-json");
const dualTargetSecret = findVisibleSecretByName("SERVICE_API_KEY");
const filePathDisabledSecrets = [
	...visibleSecrets,
	MockDisabledFileOnlyUserSecret,
];

export const FilePathDisabledStatusAndCreate: Story = {
	args: {
		filePathEnabled: false,
		secrets: filePathDisabledSecrets,
		onCreateSecret: fn(async (request) => createSecretFromRequest(request)),
	},
	play: async ({ canvasElement, args }) => {
		const user = userEvent.setup();
		const canvas = within(canvasElement);
		const body = within(canvasElement.ownerDocument.body);

		await expect(
			canvas.getByText(/File path delivery is disabled/),
		).toBeVisible();

		const dualTargetRow = within(
			canvas.getByRole("row", { name: new RegExp(dualTargetSecret.name) }),
		);
		await expect(dualTargetRow.getByText("env var")).toBeVisible();
		await expect(
			dualTargetRow.getByText(dualTargetSecret.file_path),
		).toBeVisible();

		const fileOnlyRow = within(
			canvas.getByRole("row", { name: new RegExp(fileOnlySecret.name) }),
		);
		await expect(fileOnlyRow.getByText("not injected")).toBeVisible();
		await expect(
			fileOnlyRow.getByText("Saved, not written to workspaces"),
		).toBeVisible();

		await user.click(canvas.getByRole("button", { name: "Add secret" }));
		const dialog = within(await body.findByRole("dialog"));
		await expect(dialog.queryByText("File path")).toBeNull();
		await expect(dialog.getByLabelText("Environment variable")).toBeRequired();

		await user.type(dialog.getByLabelText("Name"), "example-secret");
		await user.type(
			dialog.getByLabelText("Environment variable"),
			"EXAMPLE_SECRET",
		);
		await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
		await user.click(dialog.getByRole("button", { name: "Save" }));

		await waitFor(() => expect(args.onCreateSecret).toHaveBeenCalledTimes(1));
		expect(args.onCreateSecret).toHaveBeenCalledWith({
			name: "example-secret",
			env_name: "EXAMPLE_SECRET",
			value: PLACEHOLDER_INPUT,
		});
		await waitForDialogToClose(body);
	},
};
