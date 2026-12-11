import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
	type CreateUserSecretRequest,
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
import { renderComponent } from "#/testHelpers/renderHelpers";
import { SAVED_SECRET_VALUE_DISPLAY } from "./SecretDialog";
import { SecretsPageView } from "./SecretsPageView";

const visibleSecrets = MockUserSecrets.slice(0, 4);
const PLACEHOLDER_INPUT = "placeholder input";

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
	const secret = visibleSecrets.find((item) => item.name === name);
	if (!secret) {
		throw new Error(`No visible secret named ${name}`);
	}
	return secret;
};

type RenderProps = Partial<React.ComponentProps<typeof SecretsPageView>>;

const renderSecretsPageView = (overrides: RenderProps = {}) => {
	const onCreateSecret = vi.fn(async (request: CreateUserSecretRequest) =>
		createSecretFromRequest(request),
	);
	const onUpdateSecret = vi.fn(
		async (name: string, _request: UpdateUserSecretRequest) =>
			findVisibleSecretByName(name),
	);
	const onImportSecrets = vi.fn(async () => MockImportedUserSecrets);
	const onDeleteSecret = vi.fn(async () => {});
	const onToggleSecretEnabled = vi.fn(async () => {});

	const result = renderComponent(
		<SecretsPageView
			secrets={visibleSecrets}
			filePathEnabled
			isLoading={false}
			hasLoaded
			isCreating={false}
			isUpdating={false}
			isDeleting={false}
			onCreateSecret={onCreateSecret}
			onUpdateSecret={onUpdateSecret}
			onImportSecrets={onImportSecrets}
			onDeleteSecret={onDeleteSecret}
			onToggleSecretEnabled={onToggleSecretEnabled}
			{...overrides}
		/>,
	);

	return {
		...result,
		onCreateSecret,
		onUpdateSecret,
		onImportSecrets,
		onDeleteSecret,
		onToggleSecretEnabled,
	};
};

const openEditDialog = async (
	user: ReturnType<typeof userEvent.setup>,
	secretName: string,
) => {
	await user.click(
		screen.getByRole("button", {
			name: `Open secret actions for ${secretName}`,
		}),
	);
	await user.click(
		await screen.findByRole("menuitem", { name: "Edit secret" }),
	);
	return within(await screen.findByRole("dialog"));
};

const openDeleteDialog = async (
	user: ReturnType<typeof userEvent.setup>,
	secretName: string,
) => {
	await user.click(
		screen.getByRole("button", {
			name: `Open secret actions for ${secretName}`,
		}),
	);
	await user.click(await screen.findByRole("menuitem", { name: "Delete" }));
	return within(await screen.findByRole("dialog"));
};

const waitForDialogToClose = async () => {
	await waitFor(() => {
		expect(screen.queryByRole("dialog")).toBeNull();
	});
};

describe("SecretsPageView", () => {
	describe("creating secrets", () => {
		it("enables Save only after required fields are filled", async () => {
			const user = userEvent.setup();
			renderSecretsPageView();

			await user.click(screen.getByRole("button", { name: "Add secret" }));
			const dialog = within(await screen.findByRole("dialog"));
			const saveButton = dialog.getByRole("button", { name: "Save" });

			await user.type(dialog.getByLabelText("Name"), "example-secret");
			expect(saveButton).toBeDisabled();

			await user.type(
				dialog.getByLabelText("Environment variable"),
				"EXAMPLE_SECRET",
			);
			await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
			expect(saveButton).toBeEnabled();

			await user.click(dialog.getByRole("button", { name: "Cancel" }));
			await waitForDialogToClose();
		});

		it("submits create payload and closes the dialog", async () => {
			const user = userEvent.setup();
			const { onCreateSecret } = renderSecretsPageView();

			await user.click(screen.getByRole("button", { name: "Add secret" }));
			const dialog = within(await screen.findByRole("dialog"));
			await user.type(dialog.getByLabelText("Name"), "example-secret");
			await user.type(
				dialog.getByLabelText("Environment variable"),
				"EXAMPLE_SECRET",
			);
			await user.type(dialog.getByLabelText("File path"), "~/secrets/example");
			await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
			await user.type(dialog.getByLabelText("Description"), "Example secret");
			await user.click(dialog.getByRole("button", { name: "Save" }));

			await waitFor(() => expect(onCreateSecret).toHaveBeenCalledTimes(1));
			expect(onCreateSecret).toHaveBeenCalledWith({
				name: "example-secret",
				env_name: "EXAMPLE_SECRET",
				file_path: "~/secrets/example",
				value: PLACEHOLDER_INPUT,
				description: "Example secret",
			});
			await waitForDialogToClose();
		});

		it("binds field validation errors on create and keeps the dialog open", async () => {
			const user = userEvent.setup();
			renderSecretsPageView({
				onCreateSecret: vi.fn(async () => {
					throw mockApiError({
						message: "Validation failed.",
						validations: [
							{
								field: "env_name",
								detail: "Variable already in use. Edit existing variable.",
							},
						],
					});
				}),
			});

			await user.click(screen.getByRole("button", { name: "Add secret" }));
			const dialog = within(await screen.findByRole("dialog"));
			await user.type(dialog.getByLabelText("Name"), "duplicate-env");
			const envField = dialog.getByLabelText("Environment variable");
			await user.type(envField, "SERVICE_API_KEY");
			await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);

			const saveButton = dialog.getByRole("button", { name: "Save" });
			await waitFor(() => expect(saveButton).toBeEnabled());
			await user.click(saveButton);

			await dialog.findByText(
				"Variable already in use. Edit existing variable.",
			);
			expect(envField).toHaveAttribute("aria-invalid", "true");

			await user.click(dialog.getByRole("button", { name: "Cancel" }));
			await waitForDialogToClose();
		});

		it("keeps the dialog open and shows form error when create fails with a conflict", async () => {
			const user = userEvent.setup();
			const onCreateSecret = vi.fn(async () => {
				throw mockApiError({
					message:
						"A secret with that name, environment variable, or file path already exists.",
				});
			});
			renderSecretsPageView({ onCreateSecret });

			await user.click(screen.getByRole("button", { name: "Add secret" }));
			const dialog = within(await screen.findByRole("dialog"));
			await user.type(dialog.getByLabelText("Name"), "conflict-secret");
			await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
			await user.click(dialog.getByRole("button", { name: "Save" }));

			await waitFor(() => expect(onCreateSecret).toHaveBeenCalledTimes(1));
			await dialog.findByText(
				"A secret with that name, environment variable, or file path already exists.",
			);
			expect(dialog.getByLabelText("Name")).toHaveValue("conflict-secret");

			await user.click(dialog.getByRole("button", { name: "Cancel" }));
			await waitForDialogToClose();
		});
	});

	describe("editing secrets", () => {
		it("prefills fields, masks and restores Value on focus/blur, and disables Update until changed", async () => {
			const user = userEvent.setup();
			const secret = visibleSecrets[2];
			renderSecretsPageView();

			const dialog = await openEditDialog(user, secret.name);
			expect(dialog.getByLabelText("Name")).toHaveValue(secret.name);
			expect(dialog.getByLabelText("Name")).toBeDisabled();
			expect(dialog.getByLabelText("Description")).toHaveValue(
				secret.description,
			);
			expect(dialog.getByLabelText("Environment variable")).toHaveValue(
				secret.env_name,
			);
			expect(dialog.getByLabelText("File path")).toHaveValue(secret.file_path);

			const valueField = dialog.getByLabelText("Value");
			expect(valueField).toHaveValue(SAVED_SECRET_VALUE_DISPLAY);

			await user.click(valueField);
			expect(valueField).toHaveValue("");
			await user.tab();
			expect(valueField).toHaveValue(SAVED_SECRET_VALUE_DISPLAY);
			expect(dialog.getByRole("button", { name: "Update" })).toBeDisabled();
		});

		it("submits only changed fields on update and closes the dialog", async () => {
			const user = userEvent.setup();
			const secret = visibleSecrets[0];
			const { onUpdateSecret } = renderSecretsPageView();

			const dialog = await openEditDialog(user, secret.name);
			const description = dialog.getByLabelText("Description");
			await user.clear(description);
			await user.type(description, "Updated example description");
			await user.click(dialog.getByRole("button", { name: "Update" }));

			await waitFor(() => expect(onUpdateSecret).toHaveBeenCalledTimes(1));
			expect(onUpdateSecret).toHaveBeenCalledWith(secret.name, {
				description: "Updated example description",
			});
			await waitForDialogToClose();
		});

		it("supports clearing, undoing, and submitting a cleared secret value", async () => {
			const user = userEvent.setup();
			const secret = visibleSecrets[0];
			const { onUpdateSecret } = renderSecretsPageView();

			const dialog = await openEditDialog(user, secret.name);
			const valueField = dialog.getByLabelText("Value");
			const updateButton = dialog.getByRole("button", { name: "Update" });
			expect(updateButton).toBeDisabled();

			await user.click(dialog.getByRole("button", { name: "Clear" }));
			expect(valueField).toHaveValue("");
			expect(valueField).toBeDisabled();
			expect(updateButton).toBeEnabled();

			await user.click(dialog.getByRole("button", { name: "Undo" }));
			expect(valueField).toHaveValue(SAVED_SECRET_VALUE_DISPLAY);
			expect(valueField).toBeEnabled();
			expect(updateButton).toBeDisabled();

			await user.click(dialog.getByRole("button", { name: "Clear" }));
			await user.click(updateButton);

			await waitFor(() => expect(onUpdateSecret).toHaveBeenCalledTimes(1));
			expect(onUpdateSecret).toHaveBeenCalledWith(secret.name, { value: "" });
			await waitForDialogToClose();
		});

		it("preserves form inputs when an update mutation rejects", async () => {
			const user = userEvent.setup();
			const secret = visibleSecrets[0];
			const onUpdateSecret = vi.fn(async () => {
				throw mockApiError({ message: "Failed to update secret." });
			});
			renderSecretsPageView({ onUpdateSecret });

			const dialog = await openEditDialog(user, secret.name);
			const description = dialog.getByLabelText("Description");
			const value = dialog.getByLabelText("Value");
			await user.clear(description);
			await user.type(description, "Updated example description");
			await user.type(value, PLACEHOLDER_INPUT);
			await user.click(dialog.getByRole("button", { name: "Update" }));

			await waitFor(() => expect(onUpdateSecret).toHaveBeenCalledTimes(1));
			await dialog.findByText("Failed to update secret.");
			expect(description).toHaveValue("Updated example description");
			expect(value).toHaveValue(PLACEHOLDER_INPUT);

			await user.click(dialog.getByRole("button", { name: "Cancel" }));
			await waitForDialogToClose();
		});
	});

	describe("deleting secrets", () => {
		it("calls onDeleteSecret with the selected secret and closes the dialog", async () => {
			const user = userEvent.setup();
			const secret = visibleSecrets[0];
			const { onDeleteSecret } = renderSecretsPageView();

			const dialog = await openDeleteDialog(user, secret.name);
			await user.click(dialog.getByRole("button", { name: "Delete" }));

			await waitFor(() => expect(onDeleteSecret).toHaveBeenCalledTimes(1));
			expect(onDeleteSecret).toHaveBeenCalledWith(secret);
			await waitForDialogToClose();
		});

		it("keeps the delete dialog open when onDeleteSecret rejects", async () => {
			const user = userEvent.setup();
			const secret = visibleSecrets[0];
			const onDeleteSecret = vi.fn(async () => {
				throw mockApiError({ message: "Failed to delete secret." });
			});
			renderSecretsPageView({ onDeleteSecret });

			const dialog = await openDeleteDialog(user, secret.name);
			await user.click(dialog.getByRole("button", { name: "Delete" }));

			await waitFor(() => expect(onDeleteSecret).toHaveBeenCalledTimes(1));
			expect(
				dialog.getByRole("heading", { name: "Delete secret" }).textContent,
			).toBe("Delete secret");

			await user.click(dialog.getByRole("button", { name: "Cancel" }));
			await waitForDialogToClose();
		});
	});

	describe("importing secrets from file", () => {
		it("reads an uploaded file, submits format and content, and closes the dialog", async () => {
			const user = userEvent.setup({ applyAccept: false });
			const { onImportSecrets } = renderSecretsPageView();

			await user.click(screen.getByRole("button", { name: "Add secret" }));
			const dialog = within(await screen.findByRole("dialog"));
			await user.upload(
				dialog.getByTestId("file-upload"),
				new File(["A=1\nB=2"], "secrets.ENV", { type: "text/plain" }),
			);

			await waitFor(() => expect(onImportSecrets).toHaveBeenCalledTimes(1));
			expect(onImportSecrets).toHaveBeenCalledWith({
				format: "env",
				content: "A=1\nB=2",
			});
			await waitForDialogToClose();
		});

		it("does not invoke onImportSecrets for unsupported or oversized files", async () => {
			const user = userEvent.setup({ applyAccept: false });
			const { onImportSecrets } = renderSecretsPageView();

			await user.click(screen.getByRole("button", { name: "Add secret" }));
			const dialog = within(await screen.findByRole("dialog"));

			await user.upload(
				dialog.getByTestId("file-upload"),
				new File(["not a secret"], "bad.txt", { type: "text/plain" }),
			);
			await dialog.findByText(
				"Unsupported file type. Import a .env, .json, .yaml, or .yml file.",
			);
			expect(onImportSecrets).not.toHaveBeenCalled();

			await user.click(dialog.getByRole("button", { name: "Remove file" }));
			await user.upload(
				dialog.getByTestId("file-upload"),
				new File([new Uint8Array(MaxSecretsFileBytes + 1)], "too-large.env"),
			);
			await dialog.findByText(
				"File is too large. Import a file of 1 MiB or smaller.",
			);
			expect(onImportSecrets).not.toHaveBeenCalled();
		});

		it("disables dialog actions and ignores concurrent uploads while an import is pending", async () => {
			const user = userEvent.setup({ applyAccept: false });
			const pending = createDeferred<UserSecret[]>();
			const onImportSecrets = vi.fn(() => pending.promise);
			renderSecretsPageView({ onImportSecrets });

			await user.click(screen.getByRole("button", { name: "Add secret" }));
			const dialog = within(await screen.findByRole("dialog"));
			const input = dialog.getByTestId("file-upload");
			await user.upload(input, new File(["A=1"], "secrets.env"));

			await waitFor(() => expect(onImportSecrets).toHaveBeenCalledTimes(1));
			expect(dialog.getByRole("button", { name: "Cancel" })).toBeDisabled();
			expect(dialog.getByRole("button", { name: "Save" })).toBeDisabled();
			expect(input).toBeDisabled();

			await user.upload(input, new File(["B=2"], "second.env"));
			expect(onImportSecrets).toHaveBeenCalledTimes(1);

			pending.resolve(MockImportedUserSecrets);
			await waitForDialogToClose();
		});

		it("clears the error when removing an invalid file and succeeds on retry", async () => {
			const user = userEvent.setup({ applyAccept: false });
			const { onImportSecrets } = renderSecretsPageView();

			await user.click(screen.getByRole("button", { name: "Add secret" }));
			const dialog = within(await screen.findByRole("dialog"));
			await user.upload(
				dialog.getByTestId("file-upload"),
				new File(["not a secret"], "bad.txt"),
			);
			await dialog.findByText(
				"Unsupported file type. Import a .env, .json, .yaml, or .yml file.",
			);

			await user.click(dialog.getByRole("button", { name: "Remove file" }));
			expect(
				dialog.queryByText(
					"Unsupported file type. Import a .env, .json, .yaml, or .yml file.",
				),
			).toBeNull();

			await user.upload(
				dialog.getByTestId("file-upload"),
				new File(["A=1"], "secrets.env"),
			);
			await waitFor(() => expect(onImportSecrets).toHaveBeenCalledTimes(1));
			await waitForDialogToClose();
		});
	});

	describe("toggling secrets enabled", () => {
		it("calls onToggleSecretEnabled with the secret and next state", async () => {
			const user = userEvent.setup();
			const secret = findVisibleSecretByName("EXAMPLE_TOKEN");
			const { onToggleSecretEnabled } = renderSecretsPageView();

			const toggle = screen.getByRole("switch", {
				name: `Toggle secret ${secret.name}`,
			});
			expect(toggle).toBeChecked();

			await user.click(toggle);
			await waitFor(() =>
				expect(onToggleSecretEnabled).toHaveBeenCalledTimes(1),
			);
			expect(onToggleSecretEnabled).toHaveBeenCalledWith(secret, false);
		});

		it("keeps the switch checked when onToggleSecretEnabled rejects", async () => {
			const user = userEvent.setup();
			const secret = findVisibleSecretByName("EXAMPLE_TOKEN");
			const onToggleSecretEnabled = vi.fn(async () => {
				throw mockApiError({ message: "Failed to disable secret." });
			});
			renderSecretsPageView({ onToggleSecretEnabled });

			const toggle = screen.getByRole("switch", {
				name: `Toggle secret ${secret.name}`,
			});
			await user.click(toggle);

			await waitFor(() =>
				expect(onToggleSecretEnabled).toHaveBeenCalledTimes(1),
			);
			expect(toggle).toBeChecked();
		});

		it("disables the toggle for secrets with neither env var nor file path", () => {
			const secret = findVisibleSecretByName("SERVICE_PASSWORD");
			renderSecretsPageView();

			const toggle = screen.getByRole("switch", {
				name: `Toggle secret ${secret.name}`,
			});
			expect(toggle).not.toBeChecked();
			expect(toggle).toBeDisabled();
		});
	});

	describe("when file path delivery is disabled", () => {
		const fileOnlySecret = findVisibleSecretByName("config-json");
		const filePathDisabledSecrets = [
			...visibleSecrets,
			MockDisabledFileOnlyUserSecret,
		];

		it("hides File path, requires Environment variable, and omits file_path on create", async () => {
			const user = userEvent.setup();
			const { onCreateSecret } = renderSecretsPageView({
				filePathEnabled: false,
				secrets: filePathDisabledSecrets,
			});

			await user.click(screen.getByRole("button", { name: "Add secret" }));
			const dialog = within(await screen.findByRole("dialog"));
			expect(dialog.queryByText("File path")).toBeNull();
			expect(dialog.getByLabelText("Environment variable")).toBeRequired();

			await user.type(dialog.getByLabelText("Name"), "example-secret");
			await user.type(
				dialog.getByLabelText("Environment variable"),
				"EXAMPLE_SECRET",
			);
			await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
			await user.click(dialog.getByRole("button", { name: "Save" }));

			await waitFor(() => expect(onCreateSecret).toHaveBeenCalledTimes(1));
			expect(onCreateSecret).toHaveBeenCalledWith({
				name: "example-secret",
				env_name: "EXAMPLE_SECRET",
				value: PLACEHOLDER_INPUT,
			});
			await waitForDialogToClose();
		});

		it("clears a blocked file path and disables the file-only secret atomically", async () => {
			const user = userEvent.setup();
			const { onUpdateSecret } = renderSecretsPageView({
				filePathEnabled: false,
			});

			const dialog = await openEditDialog(user, fileOnlySecret.name);
			const updateButton = dialog.getByRole("button", { name: "Update" });
			expect(updateButton).toBeDisabled();

			await user.click(
				dialog.getByRole("button", { name: "Remove file path" }),
			);
			expect(updateButton).toBeEnabled();

			await user.click(dialog.getByRole("button", { name: "Keep file path" }));
			expect(updateButton).toBeDisabled();

			await user.click(
				dialog.getByRole("button", { name: "Remove file path" }),
			);
			await user.click(updateButton);

			await waitFor(() => expect(onUpdateSecret).toHaveBeenCalledTimes(1));
			expect(onUpdateSecret).toHaveBeenCalledWith(fileOnlySecret.name, {
				file_path: "",
				enabled: false,
			});
			await waitForDialogToClose();
		});

		it("blocks enabling a disabled file-only secret and allows adding an env var instead", async () => {
			const user = userEvent.setup();
			const onUpdateSecret = vi.fn(async () => MockDisabledFileOnlyUserSecret);
			const { onToggleSecretEnabled } = renderSecretsPageView({
				filePathEnabled: false,
				secrets: filePathDisabledSecrets,
				onUpdateSecret,
			});
			const { name } = MockDisabledFileOnlyUserSecret;

			const toggle = screen.getByRole("switch", {
				name: `Toggle secret ${name}`,
			});
			expect(toggle).toBeDisabled();
			await user.click(toggle);
			expect(onToggleSecretEnabled).not.toHaveBeenCalled();

			await user.hover(toggle);
			await waitFor(() =>
				expect(screen.getByRole("tooltip")).toHaveTextContent(
					/disabled file path delivery/,
				),
			);
			await user.unhover(toggle);

			const dialog = await openEditDialog(user, name);
			const envField = dialog.getByLabelText("Environment variable");
			await user.click(envField);
			await user.paste("LEGACY_KUBECONFIG");
			await waitFor(() => expect(envField).toHaveValue("LEGACY_KUBECONFIG"));
			await user.click(dialog.getByRole("button", { name: "Update" }));

			await waitFor(() => expect(onUpdateSecret).toHaveBeenCalledTimes(1));
			expect(onUpdateSecret).toHaveBeenCalledWith(name, {
				env_name: "LEGACY_KUBECONFIG",
			});
			await waitForDialogToClose();
		});
	});
});
