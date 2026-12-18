import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, screen, userEvent, waitFor, within } from "storybook/test";
import type { Organization } from "#/api/typesGenerated";
import { MockOrganization, MockOrganization2 } from "#/testHelpers/entities";
import { OrganizationAutocomplete } from "./OrganizationAutocomplete";

const meta: Meta<typeof OrganizationAutocomplete> = {
	title: "components/OrganizationAutocomplete",
	component: OrganizationAutocomplete,
	args: {
		onChange: fn(),
		options: [MockOrganization, MockOrganization2],
	},
};

export default meta;
type Story = StoryObj<typeof OrganizationAutocomplete>;

export const ManyOrgs: Story = {
	args: {
		value: null,
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(within(canvasElement).getByRole("combobox"));
		await screen.findByText(MockOrganization.display_name);
		await screen.findByText(MockOrganization2.display_name);
	},
};

export const ActiveSortsFirstThenAlphabetical: Story = {
	args: {
		value: MockOrganization2,
		options: [MockOrganization, MockOrganization2],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("combobox"));
		const options = await screen.findAllByRole("option");
		expect(options[0]).toHaveTextContent(MockOrganization2.display_name);
		expect(options[1]).toHaveTextContent(MockOrganization.display_name);
	},
};

export const TabbableOptions: Story = {
	args: {
		value: MockOrganization,
		optionsTabbable: true,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("combobox"));
		const options = await screen.findAllByRole("option");
		await userEvent.tab();
		expect(options[0]).toHaveFocus();
	},
};

// The selected org's check icon keeps its color when another option is
// highlighted.
export const SelectedOptionNotHighlighted: Story = {
	args: {
		value: MockOrganization,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("combobox"));
		await screen.findAllByRole("option");
		await userEvent.keyboard("{ArrowDown}");
		await waitFor(() => {
			expect(
				screen.getByRole("option", { name: MockOrganization2.display_name }),
			).toHaveAttribute("data-selected", "true");
		});
	},
};

export const WithValue: Story = {
	args: {
		value: MockOrganization2,
	},
};

export const OneOrg: Story = {
	args: {
		value: MockOrganization,
		options: [MockOrganization],
	},
};

const mockOrganizationWithLongName: Organization = {
	...MockOrganization2,
	display_name:
		"Meridian Systems Platform Engineering and Infrastructure Europe",
};

export const LongNameTooltip: Story = {
	args: {
		value: null,
		options: [MockOrganization, mockOrganizationWithLongName],
	},
	parameters: {
		viewport: { defaultViewport: "mobile1" },
		pixel: { matrix: { viewports: ["phone"] } },
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(within(canvasElement).getByRole("combobox"));
		await screen.findAllByRole("option");
	},
};
