import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, userEvent, within } from "storybook/test";
import { Table, TableBody } from "#/components/Table/Table";
import { MockOrganization2 } from "#/testHelpers/entities";
import {
	mockAIModelGPT5,
	mockAIModelNoGateway,
	mockAIModelProviderDeleted,
	mockAIModelRetired,
	mockAIModelTwoAgentConfigs,
} from "../testFixtures";
import { AIModelRow } from "./AIModelRow";

const meta: Meta<typeof AIModelRow> = {
	title: "pages/AISettingsPage/ModelsPage/AIModelRow",
	component: AIModelRow,
	args: {
		model: mockAIModelGPT5,
	},
	render: (args) => (
		<Table>
			<TableBody>
				<AIModelRow {...args} />
			</TableBody>
		</Table>
	),
};

export default meta;
type Story = StoryObj<typeof AIModelRow>;

export const Default: Story = {};

export const Retired: Story = {
	args: { model: mockAIModelRetired },
};

export const ProviderDeleted: Story = {
	args: { model: mockAIModelProviderDeleted },
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.hover(canvas.getByRole("button", { name: "Unavailable" }));
		const tooltip = await within(document.body).findByRole("tooltip");
		await expect(tooltip).toHaveTextContent(
			"The provider connected to this model has been deleted.",
		);
	},
};

export const NoGatewayConfig: Story = {
	args: { model: mockAIModelNoGateway },
};

export const TwoCoderAgentsConfigurations: Story = {
	args: { model: mockAIModelTwoAgentConfigs },
};

export const WithOrganization: Story = {
	args: {
		organization: MockOrganization2,
	},
};

// Rows link to the model's page once it exists.
export const Clickable: Story = {
	args: { onClick: fn() },
	play: async ({ canvasElement, args }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: /GPT-5/ }),
		);
		await expect(args.onClick).toHaveBeenCalled();
	},
};
