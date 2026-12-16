import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type {
	CreateUserSecretRequest,
	UpdateUserSecretRequest,
	UserSecret,
} from "#/api/typesGenerated";
import {
	MockImportedUserSecrets,
	MockUserSecrets,
	mockApiError,
} from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import * as stories from "./SecretsPageView.stories";

const { Loaded } = composeStories(stories);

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

type RenderProps = React.ComponentProps<typeof Loaded> & {
	Story?: typeof Loaded;
};

const renderSecretsPageView = ({
	Story = Loaded,
	...overrides
}: RenderProps = {}) => {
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
		<Story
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
});
