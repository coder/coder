import type { Meta, StoryObj } from "@storybook/react-vite";
import {
	expect,
	fn,
	screen,
	spyOn,
	userEvent,
	waitFor,
	within,
} from "storybook/test";
import {
	type ImportUserSecretsRequest,
	MaxSecretsFileBytes,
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

// Keep the relative timestamps stable across Pixel runs.
const updatedAt = new Date(Date.now() - 10 * 24 * 60 * 60 * 1000).toISOString();
const visibleSecrets = MockUserSecrets.slice(0, 4).map((secret) => ({
	...secret,
	updated_at: updatedAt,
}));
const PLACEHOLDER_INPUT = "placeholder input";

const meta: Meta<typeof SecretsPageView> = {
	// TODO: Stories in this file fail when pixel runs their play functions. Fix them and remove the exclude.
	parameters: { pixel: { exclude: true } },
	title: "pages/UserSettingsPage/SecretsPageView",
	component: SecretsPageView,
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

const uploadImportFile = async (canvasElement: HTMLElement, file: File) => {
	const user = userEvent.setup({ applyAccept: false });
	const canvas = within(canvasElement);
	const body = within(canvasElement.ownerDocument.body);
	await user.click(canvas.getByRole("button", { name: "Add secret" }));
	const dialog = within(await body.findByRole("dialog"));
	await user.upload(dialog.getByTestId("file-upload"), file);
	return { user, dialog, body };
};

const submitAddSecret = async (
	canvasElement: HTMLElement,
	name: string,
	envName?: string,
) => {
	const user = userEvent.setup();
	const canvas = within(canvasElement);
	await user.click(canvas.getByRole("button", { name: "Add secret" }));
	const dialog = within(await screen.findByRole("dialog"));
	await user.type(dialog.getByLabelText("Name"), name);
	if (envName) {
		await user.type(dialog.getByLabelText("Environment variable"), envName);
	}
	await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
	await user.click(dialog.getByRole("button", { name: "Save" }));
	return dialog;
};

export const Loaded: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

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

export const Loading: Story = {
	args: {
		secrets: [],
		isLoading: true,
		hasLoaded: false,
	},
};

export const ListLoadError: Story = {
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
		const dialog = await submitAddSecret(
			canvasElement,
			"duplicate-env",
			"SERVICE_API_KEY",
		);
		await dialog.findByText("Variable already in use. Edit existing variable.");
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
		const dialog = await submitAddSecret(canvasElement, "conflict-secret");
		await dialog.findByText(
			"A secret with that name, environment variable, or file path already exists.",
		);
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
		onUpdateSecret: async () => {
			throw mockApiError({ message: "Failed to update secret." });
		},
	},
	play: async ({ canvasElement }) => {
		const user = userEvent.setup();
		const canvas = within(canvasElement);
		await user.click(
			canvas.getByRole("button", {
				name: `Open secret actions for ${visibleSecrets[0].name}`,
			}),
		);
		await user.click(
			await screen.findByRole("menuitem", { name: "Edit secret" }),
		);
		const dialog = within(await screen.findByRole("dialog"));
		const description = dialog.getByLabelText("Description");
		await user.clear(description);
		await user.type(description, "Updated example description");
		await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
		await user.click(dialog.getByRole("button", { name: "Update" }));
		await dialog.findByText("Failed to update secret.");
	},
};

export const KebabActionsAndDeleteConfirmation: Story = {
	play: async ({ canvasElement }) => {
		const user = userEvent.setup();
		const canvas = within(canvasElement);
		await user.click(
			canvas.getByRole("button", {
				name: `Open secret actions for ${visibleSecrets[0].name}`,
			}),
		);
		await user.click(await screen.findByRole("menuitem", { name: "Delete" }));
		await screen.findByRole("dialog", { name: "Delete secret" });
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
		const { dialog } = await uploadImportFile(
			canvasElement,
			new File(["A=1"], "secrets.env"),
		);

		await dialog.findByTitle("Loading spinner");
	},
};

const filePathDisabledSecrets = [
	...visibleSecrets,
	{ ...MockDisabledFileOnlyUserSecret, updated_at: updatedAt },
];

export const FilePathDisabledStatusAndCreate: Story = {
	args: {
		filePathEnabled: false,
		secrets: filePathDisabledSecrets,
	},
};
