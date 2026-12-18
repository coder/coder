import { composeStories } from "@storybook/react-vite";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MaxSecretsFileBytes, type UserSecret } from "#/api/typesGenerated";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockDisabledFileOnlyUserSecret,
	MockImportedUserSecrets,
	MockUserSecrets,
	mockApiError,
} from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { SAVED_SECRET_VALUE_DISPLAY } from "./SecretDialog";
import * as stories from "./SecretsPageView.stories";

const { Loaded, EditDialogOpened, FilePathDisabledStatusAndCreate } =
	composeStories(stories);

const PLACEHOLDER_INPUT = "placeholder input";

const openAddDialog = async (user: ReturnType<typeof userEvent.setup>) => {
	const trigger = screen.getByRole("button", { name: "Add secret" });
	await user.click(trigger);
	return { trigger, dialog: within(await screen.findByRole("dialog")) };
};

const openSecretAction = async (
	user: ReturnType<typeof userEvent.setup>,
	secret: UserSecret,
	action: "Edit secret" | "Delete",
) => {
	const trigger = screen.getByRole("button", {
		name: `Open secret actions for ${secret.name}`,
	});
	await user.click(trigger);
	await user.click(await screen.findByRole("menuitem", { name: action }));
	return { trigger, dialog: within(await screen.findByRole("dialog")) };
};

describe("SecretsPageView", () => {
	it("links to the user secrets documentation", () => {
		renderComponent(<Loaded />);

		expect(screen.getByRole("link", { name: /View docs/ })).toHaveAttribute(
			"href",
			expect.stringMatching(/\/workspaces\/user-secrets$/),
		);
	});

	describe("creating secrets", () => {
		it("enables Save only after required fields are filled and discards canceled input", async () => {
			const user = userEvent.setup();
			renderComponent(<Loaded />);
			const { dialog, trigger } = await openAddDialog(user);
			const save = dialog.getByRole("button", { name: "Save" });
			const name = dialog.getByLabelText("Name");

			await user.type(name, "example-secret");
			expect(save).toBeDisabled();
			await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
			expect(save).toBeEnabled();
			await user.clear(name);
			expect(save).toBeDisabled();
			await user.type(name, "example-secret");

			await user.click(dialog.getByRole("button", { name: "Cancel" }));
			await waitFor(() => expect(trigger).toHaveFocus());
			const reopened = await openAddDialog(user);
			expect(reopened.dialog.getByLabelText("Name")).toHaveValue("");
			expect(reopened.dialog.getByLabelText("Value")).toHaveValue("");
		});

		it("submits the create payload and returns focus to Add secret", async () => {
			const user = userEvent.setup();
			const onCreateSecret = vi.fn();
			renderComponent(<Loaded onCreateSecret={onCreateSecret} />);
			const { dialog, trigger } = await openAddDialog(user);
			await user.type(dialog.getByLabelText("Name"), "example-secret");
			await user.type(
				dialog.getByLabelText("Environment variable"),
				"EXAMPLE_SECRET",
			);
			await user.type(dialog.getByLabelText("File path"), "~/secrets/example");
			await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
			await user.type(dialog.getByLabelText("Description"), "Example secret");
			await user.click(dialog.getByRole("button", { name: "Save" }));

			await waitFor(() => expect(trigger).toHaveFocus());
			expect(onCreateSecret).toHaveBeenCalledExactlyOnceWith({
				name: "example-secret",
				env_name: "EXAMPLE_SECRET",
				file_path: "~/secrets/example",
				value: PLACEHOLDER_INPUT,
				description: "Example secret",
			});
		});

		it("marks a duplicate environment variable invalid until corrected", async () => {
			const user = userEvent.setup();
			const onCreateSecret = vi.fn().mockRejectedValueOnce(
				mockApiError({
					message: "Validation failed.",
					validations: [
						{ field: "env_name", detail: "Variable already in use." },
					],
				}),
			);
			renderComponent(<Loaded onCreateSecret={onCreateSecret} />);
			const { dialog } = await openAddDialog(user);
			await user.type(dialog.getByLabelText("Name"), "duplicate-env");
			const envField = dialog.getByLabelText("Environment variable");
			await user.type(envField, "SERVICE_API_KEY");
			await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
			const save = dialog.getByRole("button", { name: "Save" });
			await user.click(save);
			await waitFor(() => expect(envField).toBeInvalid());
			expect(save).toBeDisabled();

			await user.type(envField, "_NEW");
			await user.click(save);
			expect(onCreateSecret).toHaveBeenNthCalledWith(2, {
				name: "duplicate-env",
				env_name: "SERVICE_API_KEY_NEW",
				value: PLACEHOLDER_INPUT,
			});
		});

		it("preserves the entered value when retrying a create conflict with a different name", async () => {
			const user = userEvent.setup();
			const onCreateSecret = vi.fn().mockRejectedValueOnce(
				mockApiError({
					message:
						"A secret with that name, environment variable, or file path already exists.",
				}),
			);
			renderComponent(<Loaded onCreateSecret={onCreateSecret} />);
			const { dialog } = await openAddDialog(user);
			const name = dialog.getByLabelText("Name");
			await user.type(name, "conflict-secret");
			await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
			const save = dialog.getByRole("button", { name: "Save" });
			await user.click(save);
			await user.type(name, "-new");
			await user.click(save);
			expect(onCreateSecret).toHaveBeenNthCalledWith(2, {
				name: "conflict-secret-new",
				value: PLACEHOLDER_INPUT,
			});
		});
	});

	describe("editing secrets", () => {
		it("prefills fields, masks and restores Value on focus/blur, and disables Update until changed", async () => {
			const user = userEvent.setup();
			const secret = MockUserSecrets[2];
			renderComponent(<EditDialogOpened />);

			const { dialog } = await openSecretAction(user, secret, "Edit secret");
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

		it("submits only changed fields and returns focus to the edited row", async () => {
			const user = userEvent.setup();
			const secret = MockUserSecrets[1];
			const onUpdateSecret = vi.fn();
			renderComponent(<Loaded onUpdateSecret={onUpdateSecret} />);
			const { dialog, trigger } = await openSecretAction(
				user,
				secret,
				"Edit secret",
			);
			const description = dialog.getByLabelText("Description");
			await user.clear(description);
			await user.type(description, "Updated example description");
			await user.click(dialog.getByRole("button", { name: "Update" }));

			await waitFor(() => expect(trigger).toHaveFocus());
			expect(onUpdateSecret).toHaveBeenCalledExactlyOnceWith(secret.name, {
				description: "Updated example description",
			});
		});

		it("supports clearing, undoing, and submitting a cleared secret value", async () => {
			const user = userEvent.setup();
			const secret = MockUserSecrets[0];
			const onUpdateSecret = vi.fn();
			renderComponent(<Loaded onUpdateSecret={onUpdateSecret} />);
			const { dialog } = await openSecretAction(user, secret, "Edit secret");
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
			expect(onUpdateSecret).toHaveBeenCalledExactlyOnceWith(secret.name, {
				value: "",
			});
		});

		it("preserves the description and replacement value on update retry", async () => {
			const user = userEvent.setup();
			const secret = MockUserSecrets[0];
			const onUpdateSecret = vi
				.fn()
				.mockRejectedValueOnce(
					mockApiError({ message: "Failed to update secret." }),
				);
			renderComponent(<Loaded onUpdateSecret={onUpdateSecret} />);
			const { dialog } = await openSecretAction(user, secret, "Edit secret");
			const description = dialog.getByLabelText("Description");
			await user.clear(description);
			await user.type(description, "Updated example description");
			await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
			const update = dialog.getByRole("button", { name: "Update" });
			await user.click(update);
			await user.click(update);
			expect(onUpdateSecret).toHaveBeenNthCalledWith(2, secret.name, {
				description: "Updated example description",
				value: PLACEHOLDER_INPUT,
			});
		});
	});

	describe("deleting secrets", () => {
		it("deletes the selected secret only after confirmation and allows retry after rejection", async () => {
			const user = userEvent.setup();
			const secret = MockUserSecrets[2];
			const onDeleteSecret = vi
				.fn()
				.mockRejectedValueOnce(
					mockApiError({ message: "Failed to delete secret." }),
				);
			renderComponent(<Loaded onDeleteSecret={onDeleteSecret} />);
			const { dialog } = await openSecretAction(user, secret, "Delete");
			expect(onDeleteSecret).not.toHaveBeenCalled();
			const confirm = dialog.getByRole("button", { name: "Delete" });
			await user.click(confirm);
			expect(onDeleteSecret).toHaveBeenCalledExactlyOnceWith(secret);
			await user.click(confirm);
			expect(onDeleteSecret).toHaveBeenNthCalledWith(2, secret);
		});
	});

	describe("importing secrets from file", () => {
		it("rejects unsupported and oversized files and imports only the valid retry", async () => {
			const user = userEvent.setup();
			const onImportSecrets = vi.fn(async () => MockImportedUserSecrets);
			renderComponent(<Loaded onImportSecrets={onImportSecrets} />);
			const { dialog, trigger } = await openAddDialog(user);
			fireEvent.drop(
				dialog.getByRole("button", { name: /Import secrets from a file/ }),
				{
					dataTransfer: { files: [new File(["not a secret"], "bad.txt")] },
				},
			);
			await user.click(dialog.getByRole("button", { name: "Remove file" }));
			await user.upload(
				dialog.getByTestId("file-upload"),
				new File([new Uint8Array(MaxSecretsFileBytes + 1)], "too-large.env"),
			);
			await user.click(dialog.getByRole("button", { name: "Remove file" }));
			await user.upload(
				dialog.getByTestId("file-upload"),
				new File(["A=1"], "secrets.env"),
			);
			await waitFor(() => expect(trigger).toHaveFocus());
			expect(onImportSecrets).toHaveBeenCalledExactlyOnceWith({
				format: "env",
				content: "A=1",
			});
		});

		it("imports file contents once and locks dialog actions until the import finishes", async () => {
			const user = userEvent.setup({ applyAccept: false });
			const pending = createDeferred<UserSecret[]>();
			const onImportSecrets = vi.fn(() => pending.promise);
			renderComponent(<Loaded onImportSecrets={onImportSecrets} />);
			const { dialog, trigger } = await openAddDialog(user);
			await user.type(dialog.getByLabelText("Name"), "example");
			await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
			const save = dialog.getByRole("button", { name: "Save" });
			expect(save).toBeEnabled();
			const input = dialog.getByTestId("file-upload");
			await user.upload(input, new File(["A=1\nB=2"], "secrets.ENV"));
			await waitFor(() => expect(onImportSecrets).toHaveBeenCalledTimes(1));
			expect(dialog.getByRole("button", { name: "Cancel" })).toBeDisabled();
			expect(save).toBeDisabled();
			expect(input).toBeDisabled();
			await user.upload(input, new File(["B=2"], "second.env"));
			pending.resolve(MockImportedUserSecrets);
			await waitFor(() => expect(trigger).toHaveFocus());
			expect(onImportSecrets).toHaveBeenCalledExactlyOnceWith({
				format: "env",
				content: "A=1\nB=2",
			});
		});
	});

	describe("toggling secrets enabled", () => {
		it("blocks targetless secrets but allows disabling an injected secret", async () => {
			const user = userEvent.setup();
			const onToggleSecretEnabled = vi.fn();
			renderComponent(<Loaded onToggleSecretEnabled={onToggleSecretEnabled} />);
			const blocked = screen.getByRole("switch", {
				name: "Toggle secret SERVICE_PASSWORD",
			});
			expect(blocked).not.toBeChecked();
			expect(blocked).toBeDisabled();
			await user.click(blocked);
			const secret = MockUserSecrets[0];
			const toggle = screen.getByRole("switch", {
				name: `Toggle secret ${secret.name}`,
			});
			expect(toggle).toBeChecked();
			await user.click(toggle);
			expect(onToggleSecretEnabled).toHaveBeenCalledExactlyOnceWith(
				secret,
				false,
			);
		});

		it("re-enables the checked switch for retry after a failed disable", async () => {
			const user = userEvent.setup();
			const secret = MockUserSecrets[0];
			const pending = createDeferred<undefined>();
			const onToggleSecretEnabled = vi
				.fn()
				.mockReturnValueOnce(pending.promise);
			renderComponent(<Loaded onToggleSecretEnabled={onToggleSecretEnabled} />);
			const toggle = screen.getByRole("switch", {
				name: `Toggle secret ${secret.name}`,
			});
			await user.click(toggle);
			expect(toggle).toBeDisabled();
			pending.reject(mockApiError({ message: "Failed to disable secret." }));
			await waitFor(() => expect(toggle).toBeEnabled());
			expect(toggle).toBeChecked();
			await user.click(toggle);
			expect(onToggleSecretEnabled).toHaveBeenNthCalledWith(2, secret, false);
		});
	});

	describe("when file path delivery is disabled", () => {
		it("requires an environment variable and omits file_path on create", async () => {
			const user = userEvent.setup();
			const onCreateSecret = vi.fn();
			renderComponent(
				<FilePathDisabledStatusAndCreate onCreateSecret={onCreateSecret} />,
			);
			const { dialog } = await openAddDialog(user);
			await user.type(dialog.getByLabelText("Name"), "example-secret");
			await user.type(dialog.getByLabelText("Value"), PLACEHOLDER_INPUT);
			const save = dialog.getByRole("button", { name: "Save" });
			expect(save).toBeDisabled();
			await user.type(
				dialog.getByLabelText("Environment variable"),
				"EXAMPLE_SECRET",
			);
			await user.click(save);
			await waitFor(() =>
				expect(onCreateSecret).toHaveBeenCalledExactlyOnceWith({
					name: "example-secret",
					env_name: "EXAMPLE_SECRET",
					value: PLACEHOLDER_INPUT,
				}),
			);
		});

		it("clears a blocked file path and disables the file-only secret atomically", async () => {
			const user = userEvent.setup();
			const fileOnlySecret = MockUserSecrets[1];
			const onUpdateSecret = vi.fn();
			renderComponent(
				<FilePathDisabledStatusAndCreate onUpdateSecret={onUpdateSecret} />,
			);
			const { dialog } = await openSecretAction(
				user,
				fileOnlySecret,
				"Edit secret",
			);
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
			await waitFor(() =>
				expect(onUpdateSecret).toHaveBeenCalledExactlyOnceWith(
					fileOnlySecret.name,
					{
						file_path: "",
						enabled: false,
					},
				),
			);
		});

		it("blocks enabling a disabled file-only secret and allows adding an env var instead", async () => {
			const user = userEvent.setup();
			const onUpdateSecret = vi.fn();
			const onToggleSecretEnabled = vi.fn();
			const { rerender } = renderComponent(
				<FilePathDisabledStatusAndCreate
					onUpdateSecret={onUpdateSecret}
					onToggleSecretEnabled={onToggleSecretEnabled}
				/>,
			);
			const { name } = MockDisabledFileOnlyUserSecret;
			const toggle = screen.getByRole("switch", {
				name: `Toggle secret ${name}`,
			});
			expect(toggle).toBeDisabled();
			await user.click(toggle);
			const { dialog } = await openSecretAction(
				user,
				MockDisabledFileOnlyUserSecret,
				"Edit secret",
			);
			await user.type(
				dialog.getByLabelText("Environment variable"),
				"LEGACY_KUBECONFIG",
			);
			await user.click(dialog.getByRole("button", { name: "Update" }));
			await waitFor(() =>
				expect(onUpdateSecret).toHaveBeenCalledExactlyOnceWith(name, {
					env_name: "LEGACY_KUBECONFIG",
				}),
			);
			const mockUpdatedSecret = {
				...MockDisabledFileOnlyUserSecret,
				env_name: "LEGACY_KUBECONFIG",
			};
			rerender(
				<FilePathDisabledStatusAndCreate
					secrets={[mockUpdatedSecret]}
					onToggleSecretEnabled={onToggleSecretEnabled}
				/>,
			);
			await user.click(
				screen.getByRole("switch", { name: `Toggle secret ${name}` }),
			);
			expect(onToggleSecretEnabled).toHaveBeenCalledExactlyOnceWith(
				mockUpdatedSecret,
				true,
			);
		});
	});
});
