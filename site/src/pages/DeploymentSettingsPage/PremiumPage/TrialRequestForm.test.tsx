import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { CreateTrialLicenseRequest } from "#/api/typesGenerated";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./TrialRequestForm.stories";

vi.mock(import("#/api/countriesGenerated"), async (importOriginal) => {
	const { countries } = await importOriginal();
	return { countries: countries.filter((c) => c.name === "United States") };
});

const { Default, ValidationErrors, CompanyNameOverLimit } =
	composeStories(stories);

const mockRequest = {
	email: "coder@example.com",
	first_name: "Coder",
	last_name: "McCoder",
	phone_number: "+14155552671",
	job_title: "QA",
	company_name: "a".repeat(100),
	country: "United States",
	developers: "51 - 100",
} satisfies CreateTrialLicenseRequest;

const fillFields = async (
	user: ReturnType<typeof userEvent.setup>,
	overrides: Partial<typeof mockRequest> = {},
) => {
	const values = { ...mockRequest, ...overrides };
	for (const [label, value] of [
		[/^Business email/, values.email],
		[/^First name/, values.first_name],
		[/^Last name/, values.last_name],
		[/^Company/, values.company_name],
		[/^Job title/, values.job_title],
		[/^Phone number/, values.phone_number],
	] as const) {
		if (value) {
			await user.click(screen.getByLabelText(label));
			await user.paste(value);
		}
	}
	await user.click(
		screen.getByRole("combobox", { name: /^Number of developers/ }),
	);
	await user.click(
		await screen.findByRole("option", { name: values.developers }),
	);
	if (values.country) {
		await user.click(screen.getByRole("combobox", { name: /^Country/ }));
		await user.click(
			await screen.findByRole("option", { name: /United States$/ }),
		);
	}
};

describe("TrialRequestForm", () => {
	it("blocks submission until database requirements are acknowledged", async () => {
		const user = userEvent.setup();
		const onSubmit = vi.fn();
		render(<Default onSubmit={onSubmit} />);
		await fillFields(user);
		const submit = screen.getByRole("button", { name: "Start a trial" });
		await user.click(submit);
		await screen.findByText("Please acknowledge the database requirements.");
		expect(onSubmit).not.toHaveBeenCalled();

		await user.click(screen.getByRole("checkbox"));
		await user.click(submit);
		await waitFor(() =>
			expect(onSubmit).toHaveBeenCalledExactlyOnceWith(mockRequest),
		);
	});

	it("blocks submission until a country is selected", async () => {
		const user = userEvent.setup();
		const onSubmit = vi.fn();
		render(<ValidationErrors onSubmit={onSubmit} />);
		await fillFields(user, { country: "" });
		await user.click(screen.getByRole("checkbox"));
		const submit = screen.getByRole("button", { name: "Start a trial" });
		await user.click(submit);
		await screen.findByText("Please select your country.");
		expect(onSubmit).not.toHaveBeenCalled();

		await user.click(screen.getByRole("combobox", { name: /^Country/ }));
		await user.click(
			await screen.findByRole("option", { name: /United States$/ }),
		);
		await user.click(submit);
		await waitFor(() =>
			expect(onSubmit).toHaveBeenCalledExactlyOnceWith(mockRequest),
		);
	});

	it.each([
		{
			issue: "missing email",
			field: "email",
			label: /^Business email/,
			invalid: "",
			Form: ValidationErrors,
		},
		{
			issue: "missing first name",
			field: "first_name",
			label: /^First name/,
			invalid: "",
			Form: ValidationErrors,
		},
		{
			issue: "invalid email",
			field: "email",
			label: /^Business email/,
			invalid: "not-an-email",
			Form: Default,
		},
		{
			issue: "invalid phone number",
			field: "phone_number",
			label: /^Phone number/,
			invalid: "415-555-CODE",
			Form: Default,
		},
		{
			issue: "one-character job title",
			field: "job_title",
			label: /^Job title/,
			invalid: "X",
			Form: Default,
		},
		{
			issue: "101-character company name",
			field: "company_name",
			label: /^Company/,
			invalid: "a".repeat(101),
			Form: CompanyNameOverLimit,
		},
	] as const)(
		"blocks submission until the $issue is corrected",
		async ({ field, label, invalid, Form }) => {
			const user = userEvent.setup();
			const onSubmit = vi.fn();
			render(<Form onSubmit={onSubmit} />);
			await fillFields(user, { [field]: invalid });
			await user.click(screen.getByRole("checkbox"));
			const submit = screen.getByRole("button", { name: "Start a trial" });
			await user.click(submit);
			const input = screen.getByLabelText(label);
			await waitFor(() => expect(input).toBeInvalid());
			expect(onSubmit).not.toHaveBeenCalled();

			await user.clear(input);
			await user.paste(mockRequest[field]);
			await user.click(submit);
			await waitFor(() =>
				expect(onSubmit).toHaveBeenCalledExactlyOnceWith(mockRequest),
			);
		},
	);
});
