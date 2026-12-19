import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, userEvent, within } from "storybook/test";
import {
	MockChatModelProviderDescriptor,
	MockPersonalDefaultChatModel,
} from "#/testHelpers/chatModels";
import { MockDefaultOrganization } from "#/testHelpers/entities";
import { providerInfoByIDFromDescriptors } from "../../utils/modelOptions";
import { AgentSettingsCompactionPageView } from "./AgentSettingsCompactionPageView";

const meta = {
	title: "pages/AgentsPage/AgentSettingsCompactionPageView",
	component: AgentSettingsCompactionPageView,
	args: {
		models: [
			{
				...MockPersonalDefaultChatModel,
				organization_id: MockDefaultOrganization.id,
			},
		],
		providerInfoByID: providerInfoByIDFromDescriptors([
			MockChatModelProviderDescriptor,
		]),
		organizations: [MockDefaultOrganization],
		triggersByOrganizationID: new Map(),
		loadErrors: [],
		isLoading: false,
		thresholds: [
			{
				model_config_id: MockPersonalDefaultChatModel.id,
				threshold_percent: 60,
			},
		],
		onSaveThreshold: fn(async () => undefined),
	},
} satisfies Meta<typeof AgentSettingsCompactionPageView>;

export default meta;
type Story = StoryObj<typeof AgentSettingsCompactionPageView>;

export const Default: Story = {};

export const InvalidThreshold: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const thresholdInput = await canvas.findByRole("textbox", {
			name: /GPT 4.1 Mini compaction threshold/,
		});

		await userEvent.clear(thresholdInput);
		await userEvent.type(thresholdInput, "150");
	},
};
