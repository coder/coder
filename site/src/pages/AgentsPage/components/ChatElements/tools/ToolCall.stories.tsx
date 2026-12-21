import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, userEvent, within } from "storybook/test";
import { MockChatModel } from "#/testHelpers/chatModels";
import { DesktopPanelContext } from "./DesktopPanelContext";
import { ReadFilesTool } from "./ReadFilesTool";
import { Tool } from "./Tool";
import { ToolCall } from "./ToolCall";

const meta: Meta = {
	title: "pages/AgentsPage/ChatElements/tools/ToolCall",
	decorators: [
		(Story) => (
			<div className="mx-auto w-full max-w-3xl py-6 font-sans text-xs">
				<Story />
			</div>
		),
	],
};

export default meta;
type Story = StoryObj<typeof meta>;

export const Running: Story = {
	render: () => (
		<ToolCall.Root status="running" hasContent={false}>
			<ToolCall.Header iconName="read_file" label="Reading README.md" />
		</ToolCall.Root>
	),
};

export const Completed: Story = {
	render: () => (
		<ToolCall.Root status="completed" hasContent={false}>
			<ToolCall.Header iconName="read_file" label="Read README.md" />
		</ToolCall.Root>
	),
};

export const Failed: Story = {
	render: () => (
		<ToolCall.Root
			status="error"
			isError
			errorMessage="Failed to read file"
			hasContent={false}
		>
			<ToolCall.Header iconName="read_file" label="Read README.md" />
		</ToolCall.Root>
	),
};

// A running tool call stays active even when the backend reports an
// error; the error icon only appears once the status leaves "running".
export const RunningWithBackendError: Story = {
	render: () => (
		<ToolCall.Root
			status="running"
			isError
			errorMessage="Failed to read file"
			hasContent={false}
		>
			<ToolCall.Header iconName="read_file" label="Reading README.md" />
		</ToolCall.Root>
	),
};

export const Collapsible: Story = {
	render: () => (
		<ToolCall.Root
			status="completed"
			hasContent
			ariaLabel={(expanded) =>
				expanded ? "Collapse read file" : "Expand read file"
			}
		>
			<ToolCall.Header iconName="read_file" label="Read README.md" />
			<ToolCall.Content>
				<div className="mt-1.5 rounded-md border p-3">File contents</div>
			</ToolCall.Content>
		</ToolCall.Root>
	),
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			canvas.getByRole("button", { name: "Expand read file" }),
		);
	},
};

/** FullOnly details remain visible when the user collapses a full row. */
export const RowWithDetail: Story = {
	render: () => (
		<div className="flex flex-col gap-2">
			{[false, true].map((expanded) => (
				<ToolCall.Root
					key={expanded ? "expanded" : "collapsed"}
					status="completed"
					hasContent
					defaultExpanded={expanded}
				>
					<ToolCall.Header
						iconName="spawn_agent"
						label="Spawned Workspace diagnostics"
					/>
					<ToolCall.FullOnly>
						<div className="mt-1.5 rounded-md border p-3">
							Recording preview
						</div>
					</ToolCall.FullOnly>
					<ToolCall.Content>
						<div className="mt-1.5 rounded-md border p-3">Subagent prompt</div>
					</ToolCall.Content>
				</ToolCall.Root>
			))}
		</div>
	),
};

const toolEnvironment: Omit<React.ComponentProps<typeof Tool>, "name"> = {
	organizationId: MockChatModel.organization_id,
	mcpServers: [],
	isError: false,
	subagentTitles: new Map(),
	subagentVariants: new Map(),
	shellToolDisplayMode: "auto",
	codeDiffDisplayMode: "auto",
};

/** Policy attribution and failure indicators share the line with the tool label. */
export const OneLineRows: Story = {
	render: () => (
		<ToolCall.OneLine>
			<div className="flex flex-col gap-2">
				<Tool
					{...toolEnvironment}
					name="write_file"
					args={{
						path: "src/utils/helpers.ts",
						content: "export const helper = true;\n",
					}}
					result={{ success: true }}
					hookRewritten
				/>
				<ReadFilesTool
					tools={[
						{
							id: "read-a",
							name: "read_file",
							status: "completed",
							isError: false,
							args: { path: "site/src/a.ts" },
							result: { content: "export const a = 1;" },
						},
						{
							id: "read-b",
							name: "read_file",
							status: "completed",
							isError: false,
							args: { path: "site/src/b.ts" },
							result: { content: "export const b = 2;" },
							hookRewritten: true,
						},
					]}
					expanded={false}
					onExpandedChange={fn()}
				/>
				<Tool
					{...toolEnvironment}
					name="read_file"
					status="error"
					isError
					args={{ path: "site/src/config.ts" }}
					result={{ error: "permission denied" }}
				/>
				<Tool
					{...toolEnvironment}
					name="process_output"
					killedBySignal="terminate"
					args={{ process_id: "process-123" }}
					result={{
						command: "npm start",
						output: "> Starting Vite dev server...",
						exit_code: 143,
					}}
				/>
				<Tool
					{...toolEnvironment}
					name="execute"
					args={{ command: "git fetch origin" }}
					parsedCommands={[["git", "fetch"]]}
					result={{ output: "From git.example.com:coder/coder", exit_code: 0 }}
				/>
			</div>
		</ToolCall.OneLine>
	),
};

const mockDesktopChatId = "desktop-child";
const mockDesktopWait: React.ComponentProps<typeof Tool> = {
	...toolEnvironment,
	name: "wait_agent",
	args: { chat_id: mockDesktopChatId },
	subagentVariants: new Map([[mockDesktopChatId, "computer_use"]]),
};

/** Narrow rows keep duration and status but omit desktop and recording previews. */
export const OneLineNarrow: Story = {
	render: () => (
		<ToolCall.OneLine>
			<div className="flex max-w-xs flex-col gap-2">
				<DesktopPanelContext.Provider
					value={{ desktopChatId: mockDesktopChatId, onOpenDesktop: fn() }}
				>
					<Tool {...mockDesktopWait} status="running" />
				</DesktopPanelContext.Provider>
				<Tool
					{...mockDesktopWait}
					result={{
						status: "waiting",
						title: "Set up environment",
						recording_file_id: "recording",
					}}
				/>
				<Tool
					{...toolEnvironment}
					name="execute"
					args={{
						command:
							"pnpm test src/pages/AgentsPage/components/ChatConversation",
					}}
					result={{ wall_duration_ms: 47200, exit_code: 0 }}
				/>
				<Tool
					{...toolEnvironment}
					name="execute"
					status="running"
					args={{ command: "pnpm lint" }}
				/>
			</div>
		</ToolCall.OneLine>
	),
};
