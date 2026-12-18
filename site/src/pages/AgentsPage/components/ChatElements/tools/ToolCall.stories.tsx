import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, userEvent, within } from "storybook/test";
import { MockChatModel } from "#/testHelpers/chatModels";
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
		await userEvent.tab();
		const button = canvas.getByRole("button", { name: "Expand read file" });
		expect(button).toHaveFocus();
		expect(button).toHaveAttribute("aria-expanded", "false");
		expect(canvas.queryByText("File contents")).not.toBeInTheDocument();
		await userEvent.keyboard("{Enter}");
		const expandedButton = canvas.getByRole("button", {
			name: "Collapse read file",
		});
		expect(expandedButton).toHaveAttribute("aria-expanded", "true");
		expect(canvas.getByText("File contents")).toBeVisible();
		await userEvent.keyboard(" ");
		expect(
			canvas.getByRole("button", { name: "Expand read file" }),
		).toHaveAttribute("aria-expanded", "false");
		expect(canvas.queryByText("File contents")).not.toBeInTheDocument();
	},
};

// The detail stays visible whether or not the row shows its body.
export const RowWithDetail: Story = {
	render: () => (
		<div className="flex flex-col gap-2">
			{[false, true].map((expanded) => (
				<ToolCall.Row
					key={String(expanded)}
					status="completed"
					hasContent
					defaultExpanded={expanded}
					iconName="spawn_agent"
					label="Spawned Workspace diagnostics"
					detail={
						<div className="mt-1.5 rounded-md border p-3">
							Recording preview
						</div>
					}
				>
					<div className="mt-1.5 rounded-md border p-3">Subagent prompt</div>
				</ToolCall.Row>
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
					result={{ output: "From github.com:coder/coder", exit_code: 0 }}
				/>
			</div>
		</ToolCall.OneLine>
	),
};
