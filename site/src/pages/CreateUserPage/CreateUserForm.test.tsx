import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import {
	assignableRole,
	MockAuditorRole,
	MockAuthMethodsPasswordOnly,
	MockOrganization,
	MockOrganization2,
	MockOwnerRole,
	mockApiError,
} from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { CreateUserForm } from "./CreateUserForm";

const renderForm = (
	props: Partial<React.ComponentProps<typeof CreateUserForm>> = {},
) => {
	const onSubmit = vi.fn();
	render(
		<CreateUserForm
			isLoading={false}
			onSubmit={onSubmit}
			onCancel={vi.fn()}
			authMethods={MockAuthMethodsPasswordOnly}
			showOrganizations={false}
			serviceAccountsEnabled={false}
			{...props}
		/>,
	);
	return { onSubmit };
};

describe("CreateUserForm", () => {
	describe("without the service accounts feature", () => {
		it("lists the service account option as disabled", async () => {
			const user = userEvent.setup();
			renderForm();

			await user.click(
				await screen.findByRole("combobox", { name: "Login type *" }),
			);
			const option = await screen.findByRole("option", {
				name: "Service account Requires a Premium license. Cannot log in interactively. Intended for automated pipelines, bots, and other non-human access.",
			});

			expect(option).toHaveAttribute("aria-disabled", "true");
		});

		it("does not create a service account", async () => {
			const user = userEvent.setup({ pointerEventsCheck: 0 });
			const { onSubmit } = renderForm();

			await user.click(
				await screen.findByRole("combobox", { name: "Login type *" }),
			);
			await user.click(
				await screen.findByRole("option", { name: /service account/i }),
			);
			await user.keyboard("{Escape}");
			await waitFor(() =>
				expect(screen.queryByRole("listbox")).not.toBeInTheDocument(),
			);

			await user.type(screen.getByLabelText(/username/i), "someuser");
			await user.type(screen.getByLabelText(/email/i), "someone@coder.com");
			await user.type(screen.getByTestId("password-input"), "SomePassword!");
			await user.click(screen.getByRole("button", { name: /save/i }));

			await waitFor(() => expect(onSubmit).toHaveBeenCalled());
			expect(onSubmit.mock.calls[0][0]).toMatchObject({
				login_type: "password",
				service_account: false,
			});
		});
	});

	it("describes the login type trigger with its validation error", async () => {
		const user = userEvent.setup();
		renderForm({
			error: mockApiError({
				validations: [{ field: "login_type", detail: "Login type is invalid" }],
			}),
		});

		await user.type(screen.getByLabelText(/username/i), "someuser");
		await user.type(screen.getByLabelText(/email/i), "someone@example.com");
		await user.type(screen.getByTestId("password-input"), "SomePassword!");
		await user.click(screen.getByRole("button", { name: /save/i }));

		await waitFor(() =>
			expect(
				screen.getByRole("combobox", { name: "Login type *" }),
			).toHaveAccessibleDescription("Login type is invalid"),
		);
	});

	it("describes the organization trigger with its validation error", async () => {
		server.use(http.get("/api/v2/organizations", () => HttpResponse.json([])));
		const user = userEvent.setup();
		const { onSubmit } = renderForm({ showOrganizations: true });

		await user.type(screen.getByLabelText(/username/i), "someuser");
		await user.type(screen.getByLabelText(/email/i), "someone@example.com");
		await user.type(screen.getByTestId("password-input"), "SomePassword!");
		await user.click(screen.getByRole("button", { name: /save/i }));

		await waitFor(() =>
			expect(
				screen.getByRole("combobox", { name: /organization/i }),
			).toHaveAccessibleDescription("Please select an organization."),
		);
		expect(onSubmit).not.toHaveBeenCalled();
	});

	it("keeps the loading hint on the organization picker after a submit", async () => {
		server.use(http.get("/api/v2/organizations", () => new Promise(() => {})));
		const user = userEvent.setup();
		const { onSubmit } = renderForm({ showOrganizations: true });

		await user.type(screen.getByLabelText(/username/i), "someuser");
		await user.type(screen.getByLabelText(/email/i), "someone@example.com");
		await user.type(screen.getByTestId("password-input"), "SomePassword!");
		await user.click(screen.getByRole("button", { name: /save/i }));

		await waitFor(() =>
			expect(
				screen.getByRole("combobox", { name: /organization/i }),
			).toHaveAccessibleDescription(
				"Loading organizations… Please select an organization.",
			),
		);
		expect(onSubmit).not.toHaveBeenCalled();
	});

	it("offers a retry when organizations fail to load", async () => {
		let organizationRequests = 0;
		server.use(
			http.get("/api/v2/organizations", () => {
				organizationRequests++;
				return organizationRequests === 1
					? HttpResponse.json({ message: "Boom" }, { status: 500 })
					: HttpResponse.json([MockOrganization, MockOrganization2]);
			}),
			http.post("/api/v2/authcheck", () =>
				HttpResponse.json({
					[MockOrganization.id]: true,
					[MockOrganization2.id]: true,
				}),
			),
		);
		const user = userEvent.setup();
		renderForm({ showOrganizations: true });

		await user.click(await screen.findByRole("button", { name: "Retry" }));

		await screen.findByRole("combobox", { name: /^Organization/ });
		expect(organizationRequests).toBe(2);
	});

	it("submits the roles checked in the Roles group", async () => {
		const user = userEvent.setup();
		const { onSubmit } = renderForm({
			availableRoles: [
				assignableRole(MockOwnerRole, true),
				assignableRole(MockAuditorRole, true),
			],
		});

		const roles = screen.getByRole("group", { name: "Roles" });
		await user.click(within(roles).getByRole("checkbox", { name: /auditor/i }));
		await user.type(screen.getByLabelText(/username/i), "someuser");
		await user.type(screen.getByLabelText(/email/i), "someone@example.com");
		await user.type(screen.getByTestId("password-input"), "SomePassword!");
		await user.click(screen.getByRole("button", { name: /save/i }));

		await waitFor(() => expect(onSubmit).toHaveBeenCalled());
		expect(onSubmit.mock.calls[0][0].roles).toEqual(
			new Set([MockAuditorRole.name]),
		);
	});
});
