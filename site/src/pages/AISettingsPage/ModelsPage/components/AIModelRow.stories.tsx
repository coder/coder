import type { Meta, StoryObj } from "@storybook/react-vite";
import { screen, userEvent, within } from "storybook/test";
import { Table, TableBody } from "#/components/Table/Table";
import { MockOrganization2 } from "#/testHelpers/entities";
import {
	mockAIModelConfigsDisabled,
	mockAIModelGPT5,
	mockAIModelNoGateway,
	mockAIModelPriceRemoved,
	mockAIModelProviderDeleted,
	mockAIModelProviderDisabled,
	mockAIModelTwoAgentConfigs,
} from "../testFixtures";
import { AIModelRow } from "./AIModelRow";

const meta: Meta<typeof AIModelRow> = {
	title: "pages/AISettingsPage/ModelsPage/AIModelRow",
	component: AIModelRow,
	args: {
		model: mockAIModelGPT5,
		link: "/ai/settings/models/gpt-5",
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

export const ProviderDeleted: Story = {
	args: { model: mockAIModelProviderDeleted },
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.hover(canvas.getByRole("button", { name: "Unavailable" }));
		await screen.findByRole("tooltip");
	},
};

export const ProviderDisabled: Story = {
	args: { model: mockAIModelProviderDisabled },
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.hover(canvas.getByRole("button", { name: "Unavailable" }));
		await screen.findByRole("tooltip");
	},
};

export const ConfigurationsDisabled: Story = {
	args: { model: mockAIModelConfigsDisabled },
};

export const NoGatewayConfig: Story = {
	args: { model: mockAIModelNoGateway },
};

export const OrganizationPriceRemoved: Story = {
	args: { model: mockAIModelPriceRemoved },
};

export const TwoCoderAgentsConfigurations: Story = {
	args: { model: mockAIModelTwoAgentConfigs },
};

export const WithOrganization: Story = {
	args: {
		organization: MockOrganization2,
	},
};
