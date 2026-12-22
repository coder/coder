import type { Meta, StoryObj } from "@storybook/react-vite";
import { type FormikErrors, type FormikTouched, useFormik } from "formik";
import { fn, screen, userEvent, within } from "storybook/test";
import type { Chat } from "#/api/typesGenerated";
import { MockChat } from "#/testHelpers/chatEntities";
import {
	MockPersonalModelOptions,
	MockPersonalReasoningChatModel,
} from "#/testHelpers/chatModels";
import {
	MockChatProject,
	MockDefaultOrganization,
	MockOrganization2,
} from "#/testHelpers/entities";
import { pixelWithPhone } from "#/testHelpers/pixel";
import { AutomationForm } from "./AutomationForm";
import type { AutomationFormValues } from "./automationValues";

type AutomationFormStoryProps = Omit<
	React.ComponentProps<typeof AutomationForm>,
	"form" | "automation"
> & {
	initialValues?: Partial<AutomationFormValues>;
	initialErrors?: FormikErrors<AutomationFormValues>;
	initialTouched?: FormikTouched<AutomationFormValues>;
};

const mockOwnedChat: Chat = {
	...MockChat,
	organization_id: MockDefaultOrganization.id,
	title: "Review launch checklist",
};

const mockLongChat: Chat = {
	...mockOwnedChat,
	id: "chat-with-long-title",
	title:
		"Investigate the multi-region deployment pipeline and summarize all remaining launch risks for the infrastructure team",
};

const AutomationFormStory: React.FC<AutomationFormStoryProps> = ({
	initialValues,
	initialErrors,
	initialTouched,
	...props
}) => {
	const form = useFormik<AutomationFormValues>({
		initialValues: {
			organization_id: MockDefaultOrganization.id,
			enabled: true,
			name: "Daily review",
			prompt:
				"Summarize the open pull requests and highlight anything blocked.",
			target_mode: "new_chat",
			schedule_cron: "0 9 * * 1-5",
			schedule_time_zone: "UTC",
			target_chat_id: "",
			new_chat_model_config_id: MockPersonalReasoningChatModel.id,
			project_id: MockChatProject.id,
			...initialValues,
		},
		initialErrors,
		initialTouched,
		onSubmit: fn(),
	});

	return <AutomationForm {...props} form={form} />;
};

const meta = {
	title: "pages/AgentsPage/AgentCreateAutomationForm",
	component: AutomationFormStory,
	args: {
		organizations: [MockDefaultOrganization, MockOrganization2],
		modelOptions: MockPersonalModelOptions,
		projects: [MockChatProject],
		chats: [mockOwnedChat, mockLongChat],
		loadingModels: false,
		loadingProjects: false,
		loadingChats: false,
		hasMoreChats: false,
		loadingMoreChats: false,
		onLoadMoreChats: fn(),
		canSubmit: true,
		isPending: false,
		submitError: undefined,
		onCancel: fn(),
	},
	decorators: [
		(Story) => (
			<div className="mx-auto w-full max-w-3xl p-4 pt-8">
				<Story />
			</div>
		),
	],
} satisfies Meta<typeof AutomationFormStory>;

export default meta;
type Story = StoryObj<typeof meta>;

export const ScheduleNewChat: Story = {};

export const ScheduleExistingChat: Story = {
	args: {
		initialValues: {
			target_mode: "existing_chat",
			target_chat_id: mockOwnedChat.id,
		},
		hasMoreChats: true,
	},
};

export const ModelPickerOpen: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("combobox", { name: /^Model\b/ }),
		);
	},
};

export const TimeZonePickerOpen: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: /^Time zone\b/ }),
		);
		await userEvent.type(
			screen.getByRole("combobox", { name: "Search time zone" }),
			"America/New_York",
		);
	},
};

export const ChatPickerOpen: Story = {
	args: ScheduleExistingChat.args,
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: /^Existing chat\b/ }),
		);
	},
};

export const LoadingModels: Story = {
	args: {
		modelOptions: [],
		canSubmit: false,
		loadingModels: true,
		initialValues: { new_chat_model_config_id: "" },
	},
};

export const SelectedModelUnavailable: Story = {
	args: {
		modelOptions: [],
		canSubmit: false,
	},
};

export const EmptyResources: Story = {
	args: {
		modelOptions: [],
		canSubmit: false,
		projects: [],
		initialValues: { new_chat_model_config_id: "", project_id: "" },
	},
};

export const EmptyProjects: Story = {
	args: {
		projects: [],
		initialValues: { project_id: "" },
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: /^Project\b/ }),
		);
	},
};

export const EmptyChats: Story = {
	args: {
		chats: [],
		canSubmit: false,
		initialValues: { target_mode: "existing_chat", target_chat_id: "" },
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: /^Existing chat\b/ }),
		);
	},
};

export const SubmitError: Story = {
	args: {
		submitError: {
			message: "Could not create the automation.",
			detail: "Check the automations list before trying again.",
		},
	},
};

export const FieldErrors: Story = {
	args: {
		initialValues: {
			name: "",
			prompt: "",
			new_chat_model_config_id: "",
			schedule_cron: "invalid",
		},
		initialErrors: {
			name: "Enter a name.",
			prompt: "Enter a prompt.",
			new_chat_model_config_id: "Select a model.",
			schedule_cron: "Enter a five-field cron expression.",
		},
		initialTouched: {
			name: true,
			prompt: true,
			new_chat_model_config_id: true,
			schedule_cron: true,
		},
	},
};

export const Pending: Story = {
	args: { isPending: true },
};

const mockLongModelOptions = MockPersonalModelOptions.filter(
	(option) => option.id === MockPersonalReasoningChatModel.id,
).map((option) => ({
	...option,
	displayName:
		"Advanced reasoning model for an unusually long release engineering project title",
}));
const mockLongProject = {
	...MockChatProject,
	name: "Cross-functional launch planning and infrastructure readiness for all regions",
};

export const LongLabels: Story = {
	args: {
		modelOptions: mockLongModelOptions,
		projects: [mockLongProject],
	},
};

export const Mobile: Story = {
	...ScheduleNewChat,
	parameters: { pixel: { matrix: pixelWithPhone } },
	globals: { viewport: { value: "iphone12", isRotated: false } },
};
