import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./TrialRequestForm.stories";

vi.mock(import("#/api/countriesGenerated"), async (importOriginal) => {
	const { countries } = await importOriginal();
	return { countries: countries.filter((c) => c.name === "United States") };
});

const { Default, ValidationErrors, CompanyNameOverLimit } =
	composeStories(stories);

const COMPLETE_REQUEST = {
	email: "coder@coder.com",
	first_name: "Coder",
	last_name: "McCoder",
	phone_number: "+14155552671",
	job_title: "Platform Engineer",
	company_name: "Coder",
	country: "United States",
	developers: "51 - 100",
};

const fillValidFields = async (
	user: ReturnType<typeof userEvent.setup>,
	overrides: Partial<typeof COMPLETE_REQUEST> = {},
) => {
	const values = { ...COMPLETE_REQUEST, ...overrides };

	if (values.email) {
		await user.click(screen.getByLabelText(/^Business email/));
		await user.paste(values.email);
	}
	if (values.first_name) {
		await user.click(screen.getByLabelText(/^First name/));
		await user.paste(values.first_name);
	}
	if (values.last_name) {
		await user.click(screen.getByLabelText(/^Last name/));
		await user.paste(values.last_name);
	}
	if (values.company_name) {
		await user.click(screen.getByLabelText(/^Company/));
		await user.paste(values.company_name);
	}
	if (values.job_title) {
		await user.click(screen.getByLabelText(/^Job title/));
		await user.paste(values.job_title);
	}
	if (values.phone_number) {
		await user.click(screen.getByLabelText(/^Phone number/));
		await user.paste(values.phone_number);
	}
};

describe("TrialRequestForm", () => {
	it("blocks submission until database requirements are acknowledged", async () => {
		const user = userEvent.setup();
		const onSubmit = vi.fn();
		render(<Default onSubmit={onSubmit} />);

		const submit = screen.getByRole("button", { name: "Start a trial" });
		expect(submit).toBeEnabled();

		await user.click(submit);

		await screen.findByText("Please acknowledge the database requirements.");
		expect(onSubmit).not.toHaveBeenCalled();
	});

	it("blocks submission when required fields are empty", async () => {
		const user = userEvent.setup();
		const onSubmit = vi.fn();
		render(<ValidationErrors onSubmit={onSubmit} />);

		await user.click(screen.getByRole("checkbox"));
		await user.click(screen.getByRole("button", { name: "Start a trial" }));

		await screen.findByText("Please enter an email address.");
		expect(screen.getByText("Please enter your first name.")).toHaveTextContent(
			"Please enter your first name.",
		);
		expect(screen.getByText("Please select your country.")).toHaveTextContent(
			"Please select your country.",
		);
		expect(onSubmit).not.toHaveBeenCalled();
	});

	it("blocks submission with an invalid email address", async () => {
		const user = userEvent.setup();
		const onSubmit = vi.fn();
		render(<Default onSubmit={onSubmit} />);

		await fillValidFields(user, { email: "" });
		await user.type(screen.getByLabelText(/^Business email/), "not-an-email");
		await user.click(screen.getByRole("checkbox"));
		await user.click(screen.getByRole("button", { name: "Start a trial" }));

		await screen.findByText("Please enter a valid email address.");
		expect(onSubmit).not.toHaveBeenCalled();
	});

	it("blocks submission with an invalid phone number", async () => {
		const user = userEvent.setup();
		const onSubmit = vi.fn();
		render(<Default onSubmit={onSubmit} />);

		await fillValidFields(user, { phone_number: "" });
		await user.type(screen.getByLabelText(/^Phone number/), "415-555-CODE");
		await user.click(screen.getByRole("checkbox"));
		await user.click(screen.getByRole("button", { name: "Start a trial" }));

		await screen.findByText(
			"Phone number should be in international format (e.g. +14155552671).",
		);
		expect(onSubmit).not.toHaveBeenCalled();
	});

	it("blocks submission when job title is shorter than 2 characters", async () => {
		const user = userEvent.setup();
		const onSubmit = vi.fn();
		render(<Default onSubmit={onSubmit} />);

		await fillValidFields(user, { job_title: "" });
		await user.type(screen.getByLabelText(/^Job title/), "X");
		await user.click(screen.getByRole("checkbox"));
		await user.click(screen.getByRole("button", { name: "Start a trial" }));

		await screen.findByText("Job title should be at least 2 characters.");
		expect(onSubmit).not.toHaveBeenCalled();
	});

	it("blocks submission when company name exceeds 100 characters", async () => {
		const user = userEvent.setup();
		const onSubmit = vi.fn();
		render(<CompanyNameOverLimit onSubmit={onSubmit} />);

		await fillValidFields(user, { company_name: "a".repeat(101) });
		await user.click(
			screen.getByRole("combobox", { name: /^Number of developers/ }),
		);
		await user.click(
			await screen.findByRole("option", { name: COMPLETE_REQUEST.developers }),
		);
		await user.click(screen.getByRole("combobox", { name: /^Country/ }));
		await user.click(
			await screen.findByRole("option", { name: /United States$/ }),
		);
		await user.click(screen.getByRole("checkbox"));
		const submit = screen.getByRole("button", { name: "Start a trial" });
		await user.click(submit);

		await screen.findByText(
			"This cannot be longer than 100 characters. (101/100)",
		);
		expect(onSubmit).not.toHaveBeenCalled();

		await user.click(screen.getByLabelText(/^Company/));
		await user.keyboard("{End}{Backspace}");
		await user.click(submit);
		await waitFor(() => {
			expect(onSubmit).toHaveBeenCalledExactlyOnceWith({
				...COMPLETE_REQUEST,
				company_name: "a".repeat(100),
			});
		});
	});
});
