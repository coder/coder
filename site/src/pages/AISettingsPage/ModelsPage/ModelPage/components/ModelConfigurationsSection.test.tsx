import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { AIModel, ChatModel } from "#/api/typesGenerated";
import { mockApiError } from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { mockAIModel, mockGPT5 } from "../../testFixtures";
import type { ConfigurationEditing } from "../configurationRequests";
import { ModelConfigurationsSection } from "./ModelConfigurationsSection";

const mockLowEffortConfiguration: ChatModel = {
	...mockGPT5,
	id: "model-gpt5-low",
	display_name: "GPT-5 (low effort)",
	is_default: false,
};

const mockModelWithTwoConfigurations: AIModel = {
	...mockAIModel,
	coder_agents_configurations: [mockGPT5, mockLowEffortConfiguration],
};

const renderSection = (overrides: Partial<ConfigurationEditing> = {}) => {
	const editing: ConfigurationEditing = {
		canCreate: true,
		canUpdate: true,
		canDelete: true,
		canShare: false,
		organizationDefault: mockGPT5,
		organizationDefaultLoaded: true,
		onCreate: vi.fn().mockResolvedValue(undefined),
		onUpdate: vi.fn().mockResolvedValue(undefined),
		onDelete: vi.fn().mockResolvedValue(undefined),
		...overrides,
	};
	const renderWith = (model: AIModel) => (
		<ModelConfigurationsSection
			model={model}
			modelUnavailable={false}
			editing={editing}
		/>
	);
	const view = renderComponent(renderWith(mockModelWithTwoConfigurations));
	return {
		...editing,
		/** Delivers a refetched model, as the page does. */
		refetch: (model: AIModel) => view.rerender(renderWith(model)),
	};
};

const openMenu = async (
	user: ReturnType<typeof userEvent.setup>,
	name: string,
) => {
	await user.click(screen.getByRole("button", { name: `${name} actions` }));
};

describe("ModelConfigurationsSection", () => {
	it("saves the changed fields of one configuration", async () => {
		const user = userEvent.setup();
		const { onUpdate } = renderSection();

		await user.click(
			screen.getByRole("button", { name: "GPT-5 (low effort)" }),
		);
		const form = screen.getByRole("form", { name: "GPT-5 (low effort)" });
		const displayName = within(form).getByLabelText("Display name");
		await user.clear(displayName);
		await user.type(displayName, " GPT-5 fast ");
		const contextLimit = within(form).getByLabelText(/Context limit/);
		await user.clear(contextLimit);
		await user.type(contextLimit, "64000");
		await user.click(
			within(form).getByRole("button", { name: "Save configuration" }),
		);

		expect(onUpdate).toHaveBeenCalledWith(mockLowEffortConfiguration.id, {
			display_name: "GPT-5 fast",
			context_limit: 64000,
		});
	});

	it("sends the provider options only when one of them changed", async () => {
		const user = userEvent.setup();
		const { onUpdate } = renderSection();

		await user.click(
			screen.getByRole("button", { name: "GPT-5 (low effort)" }),
		);
		const form = screen.getByRole("form", { name: "GPT-5 (low effort)" });
		await user.click(within(form).getByRole("button", { name: /Advanced/ }));
		await user.type(within(form).getByLabelText(/Temperature/), "0.5");
		await user.click(
			within(form).getByRole("button", { name: "Save configuration" }),
		);

		expect(onUpdate).toHaveBeenCalledWith(mockLowEffortConfiguration.id, {
			model_config: expect.objectContaining({ temperature: 0.5 }),
		});
	});

	it("keeps the edits when a save fails, so a retry sends them", async () => {
		const user = userEvent.setup();
		const { onUpdate } = renderSection({
			onUpdate: vi
				.fn()
				.mockRejectedValueOnce(mockApiError({ message: "Save failed." }))
				.mockResolvedValue(undefined),
		});

		await user.click(
			screen.getByRole("button", { name: "GPT-5 (low effort)" }),
		);
		const form = screen.getByRole("form", { name: "GPT-5 (low effort)" });
		const contextLimit = within(form).getByLabelText(/Context limit/);
		await user.clear(contextLimit);
		await user.type(contextLimit, "64000");
		await user.click(
			within(form).getByRole("button", { name: "Save configuration" }),
		);

		await screen.findByText("Save failed.");
		await user.click(
			within(form).getByRole("button", { name: "Save configuration" }),
		);

		expect(onUpdate).toHaveBeenCalledTimes(2);
		expect(onUpdate).toHaveBeenLastCalledWith(mockLowEffortConfiguration.id, {
			context_limit: 64000,
		});
	});

	it("discards cancelled edits, so a later save sends only new ones", async () => {
		const user = userEvent.setup();
		const { onUpdate } = renderSection();

		await user.click(
			screen.getByRole("button", { name: "GPT-5 (low effort)" }),
		);
		const form = screen.getByRole("form", { name: "GPT-5 (low effort)" });
		const displayName = within(form).getByLabelText("Display name");
		await user.clear(displayName);
		await user.type(displayName, "Discarded");
		await user.click(
			await within(form).findByRole("button", { name: "Cancel" }),
		);
		expect(
			screen.getByRole("button", { name: "GPT-5 (low effort)" }),
		).toHaveFocus();
		const contextLimit = within(form).getByLabelText(/Context limit/);
		await user.clear(contextLimit);
		await user.type(contextLimit, "64000");
		await user.click(
			await within(form).findByRole("button", { name: "Save configuration" }),
		);

		expect(onUpdate).toHaveBeenCalledWith(mockLowEffortConfiguration.id, {
			context_limit: 64000,
		});
	});

	it("disables a configuration from its menu", async () => {
		const user = userEvent.setup();
		const { onUpdate } = renderSection();

		await openMenu(user, "GPT-5 (low effort)");
		await user.click(screen.getByRole("menuitem", { name: "Disable" }));

		expect(onUpdate).toHaveBeenCalledWith(mockLowEffortConfiguration.id, {
			enabled: false,
		});
	});

	it("doesn't disable the default, and says why Disable and Delete are unavailable", async () => {
		const user = userEvent.setup();
		const { onUpdate } = renderSection();

		await openMenu(user, "GPT-5");
		for (const name of ["Disable", "Delete…"]) {
			expect(
				screen.getByRole("menuitem", { name }),
			).toHaveAccessibleDescription(
				"Set another configuration as default first.",
			);
		}
		await user.click(screen.getByRole("menuitem", { name: "Disable" }));

		expect(onUpdate).not.toHaveBeenCalled();
	});

	it("asks before taking the default from another configuration", async () => {
		const user = userEvent.setup();
		const { onUpdate } = renderSection();

		await openMenu(user, "GPT-5 (low effort)");
		await user.click(screen.getByRole("menuitem", { name: "Set as default" }));
		expect(onUpdate).not.toHaveBeenCalled();
		await user.click(screen.getByRole("button", { name: "Set as default" }));

		expect(onUpdate).toHaveBeenCalledWith(mockLowEffortConfiguration.id, {
			is_default: true,
		});
	});

	it("sets the default at once when the organization has none", async () => {
		const user = userEvent.setup();
		const { onUpdate } = renderSection({ organizationDefault: undefined });

		await openMenu(user, "GPT-5 (low effort)");
		await user.click(screen.getByRole("menuitem", { name: "Set as default" }));

		expect(onUpdate).toHaveBeenCalledWith(mockLowEffortConfiguration.id, {
			is_default: true,
		});
	});

	it("doesn't set the default while the organization's default is unknown", async () => {
		const user = userEvent.setup();
		const { onUpdate } = renderSection({
			organizationDefault: undefined,
			organizationDefaultLoaded: false,
		});

		await openMenu(user, "GPT-5 (low effort)");
		await user.click(screen.getByRole("menuitem", { name: "Set as default" }));

		expect(onUpdate).not.toHaveBeenCalled();
	});

	it("deletes a configuration after confirmation", async () => {
		const user = userEvent.setup();
		const { onDelete } = renderSection();

		await openMenu(user, "GPT-5 (low effort)");
		await user.click(screen.getByRole("menuitem", { name: "Delete…" }));
		await user.click(
			screen.getByRole("button", { name: "Delete configuration" }),
		);

		expect(onDelete).toHaveBeenCalledWith(mockLowEffortConfiguration.id);
		await waitFor(() =>
			expect(
				screen.getByRole("button", { name: "Add configuration" }),
			).toHaveFocus(),
		);
	});

	it("adds a configuration for the model", async () => {
		const user = userEvent.setup();
		const { onCreate } = renderSection();

		await user.click(screen.getByRole("button", { name: "Add configuration" }));
		const form = screen.getByRole("form", {
			name: `${mockAIModel.model} (not saved)`,
		});
		await user.type(within(form).getByLabelText(/Context limit/), "32000");
		await user.click(
			within(form).getByRole("button", { name: "Save configuration" }),
		);

		expect(onCreate).toHaveBeenCalledWith({
			ai_provider_id: mockAIModel.provider.id,
			model: mockAIModel.model,
			enabled: true,
			is_default: false,
			context_limit: 32000,
		});
		await waitFor(() =>
			expect(
				screen.getByRole("button", { name: "Add configuration" }),
			).toHaveFocus(),
		);
	});

	it("duplicates a configuration's saved settings, but not its default or unsaved edits", async () => {
		const user = userEvent.setup();
		const { onCreate } = renderSection();

		await user.click(screen.getByRole("button", { name: "GPT-5" }));
		const contextLimit = within(
			screen.getByRole("form", { name: "GPT-5" }),
		).getByLabelText(/Context limit/);
		await user.clear(contextLimit);
		await user.type(contextLimit, "64000");
		await openMenu(user, "GPT-5");
		await user.click(screen.getByRole("menuitem", { name: "Duplicate" }));
		// The draft's name tells it apart from the configuration it copies.
		await user.click(
			within(screen.getByRole("form", { name: "GPT-5 (not saved)" })).getByRole(
				"button",
				{ name: "Save configuration" },
			),
		);

		expect(onCreate).toHaveBeenCalledWith({
			ai_provider_id: mockAIModel.provider.id,
			model: mockAIModel.model,
			enabled: true,
			is_default: false,
			display_name: mockGPT5.display_name,
			context_limit: mockGPT5.context_limit,
			compression_threshold: mockGPT5.compression_threshold,
		});
	});

	it("doesn't save a cleared display name or compression threshold, which the server would keep", async () => {
		const user = userEvent.setup();
		const { onUpdate } = renderSection();

		await user.click(
			screen.getByRole("button", { name: "GPT-5 (low effort)" }),
		);
		const form = screen.getByRole("form", { name: "GPT-5 (low effort)" });
		const save = () =>
			user.click(
				within(form).getByRole("button", { name: "Save configuration" }),
			);
		await user.clear(within(form).getByLabelText("Display name"));
		await save();
		await user.click(within(form).getByRole("button", { name: "Cancel" }));
		await user.click(within(form).getByRole("button", { name: /Advanced/ }));
		await user.clear(within(form).getByLabelText(/Compression threshold/));
		await save();

		expect(onUpdate).not.toHaveBeenCalled();
	});

	it("shows another admin's change in a panel without edits, and keeps a panel's edits without reverting the change", async () => {
		const user = userEvent.setup();
		const { onUpdate, refetch } = renderSection();

		await user.click(screen.getByRole("button", { name: "GPT-5" }));
		await user.click(
			screen.getByRole("button", { name: "GPT-5 (low effort)" }),
		);
		const editedLimit = within(
			screen.getByRole("form", { name: "GPT-5" }),
		).getByLabelText(/Context limit/);
		await user.clear(editedLimit);
		await user.type(editedLimit, "64000");
		refetch({
			...mockModelWithTwoConfigurations,
			coder_agents_configurations: [
				{ ...mockGPT5, display_name: "GPT-5 renamed" },
				{ ...mockLowEffortConfiguration, context_limit: 100000 },
			],
		});

		await waitFor(() =>
			expect(
				within(
					screen.getByRole("form", { name: "GPT-5 (low effort)" }),
				).getByLabelText(/Context limit/),
			).toHaveValue("100000"),
		);
		expect(editedLimit).toHaveValue("64000");
		await user.click(
			within(screen.getByRole("form", { name: "GPT-5 renamed" })).getByRole(
				"button",
				{ name: "Save configuration" },
			),
		);
		expect(onUpdate).toHaveBeenCalledWith(mockGPT5.id, {
			context_limit: 64000,
		});
	});
});
