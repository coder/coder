import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";
import { MockMemory, MockReadMemoryResult } from "#/testHelpers/chatEntities";
import { ConsolidateMemoryTool, MemoryTool } from "./MemoryTool";

const mockReleaseFreeze = {
	name: "release-freeze",
	description: "Releases are frozen from Dec 23, 2026 to Jan 4, 2027.",
	body: "No releases between **Dec 23, 2026** and **Jan 4, 2027**.\n\nBackports wait until the freeze ends.",
};

const mockReleaseDay = {
	name: "release-day",
	description: "Releases ship on the first Tuesday of each month.",
};

const mockReleaseBranch = {
	name: "release-branch",
	description: "Release branches are cut a week before the release.",
};

const expandAll: Story["play"] = async ({ canvasElement }) => {
	const findCollapsed = () =>
		within(canvasElement).queryAllByRole("button", { expanded: false });

	// Opening a consolidation reveals more collapsed rows.
	for (
		let toggles = findCollapsed();
		toggles.length > 0;
		toggles = findCollapsed()
	) {
		for (const toggle of toggles) {
			await userEvent.click(toggle);
		}
	}
};

const meta: Meta<typeof MemoryTool> = {
	title: "pages/AgentsPage/ChatElements/tools/MemoryTool",
	component: MemoryTool,
	args: {
		name: "read_memory",
		status: "completed",
		args: { name: MockReadMemoryResult.name },
		result: MockReadMemoryResult,
		isError: false,
	},
	decorators: [
		(Story) => (
			<div className="mx-auto w-full max-w-3xl space-y-1 py-6 font-sans text-xs">
				<Story />
			</div>
		),
	],
};
export default meta;
type Story = StoryObj<typeof MemoryTool>;

export const Collapsed: Story = {
	render: (args) => (
		<>
			<MemoryTool {...args} />
			<MemoryTool
				{...args}
				name="save_memory"
				args={mockReleaseFreeze}
				result={{ saved: mockReleaseFreeze.name }}
			/>
			<MemoryTool
				{...args}
				name="delete_memory"
				args={{ name: mockReleaseDay.name }}
				result={{ deleted: mockReleaseDay }}
			/>
		</>
	),
};

export const Expanded: Story = {
	...Collapsed,
	play: expandAll,
};

export const LongFactTruncates: Story = {
	...Collapsed,
	decorators: [
		(Story) => (
			<div className="w-80 space-y-1">
				<Story />
			</div>
		),
	],
	play: expandAll,
};

export const Running: Story = {
	args: { status: "running", result: undefined },
	render: (args) => (
		<>
			<MemoryTool {...args} />
			<MemoryTool {...args} name="save_memory" args={mockReleaseFreeze} />
			<MemoryTool {...args} name="save_memory" args='{"name": "rel' />
			<MemoryTool
				{...args}
				name="delete_memory"
				args={{ name: mockReleaseDay.name }}
			/>
			<ConsolidateMemoryTool {...args} name="consolidate_memory" args={{}} />
		</>
	),
};

export const Failed: Story = {
	args: { status: "error", isError: true },
	render: (args) => (
		<>
			<MemoryTool {...args} result={{ error: "memory was not found" }} />
			<MemoryTool
				{...args}
				name="save_memory"
				args={mockReleaseFreeze}
				result={{
					error:
						"memory is full (200/200); use consolidate_memory to merge overlapping memories and drop stale ones, and include this memory in its save list",
				}}
			/>
			<MemoryTool
				{...args}
				name="delete_memory"
				args={{ name: mockReleaseDay.name }}
				result="failed to delete memory"
			/>
			<ConsolidateMemoryTool
				{...args}
				name="consolidate_memory"
				args={{ delete: [mockReleaseDay.name] }}
				result={{
					error: 'memory not found: "release-day"; no changes were applied',
				}}
			/>
		</>
	),
	play: expandAll,
};

export const UpdatedMemory: Story = {
	render: (args) => (
		<ConsolidateMemoryTool
			{...args}
			name="consolidate_memory"
			args={{ delete: [mockReleaseFreeze.name], save: [mockReleaseFreeze] }}
			result={{
				deleted: [
					{
						name: mockReleaseFreeze.name,
						description: "Releases are frozen in December.",
					},
				],
			}}
		/>
	),
	play: expandAll,
};

export const ConsolidatedManyMemories: Story = {
	args: { name: "consolidate_memory" },
	render: (args) => (
		<>
			<ConsolidateMemoryTool
				{...args}
				args={{
					delete: [mockReleaseDay.name, mockReleaseBranch.name],
					save: [mockReleaseFreeze],
				}}
				result={{ deleted: [mockReleaseDay, mockReleaseBranch] }}
			/>
			<ConsolidateMemoryTool
				{...args}
				args={{
					delete: [mockReleaseDay.name],
					save: [mockReleaseFreeze, MockMemory],
				}}
				result={{ deleted: [mockReleaseDay] }}
			/>
			<ConsolidateMemoryTool
				{...args}
				args={{ delete: [mockReleaseDay.name, mockReleaseBranch.name] }}
				result={{ deleted: [mockReleaseDay, mockReleaseBranch] }}
			/>
			<ConsolidateMemoryTool
				{...args}
				args={{ save: [mockReleaseFreeze, MockMemory] }}
				result={{ deleted: [] }}
			/>
			<ConsolidateMemoryTool
				{...args}
				args={{ delete: [mockReleaseBranch.name], save: [mockReleaseFreeze] }}
				result={{ deleted: [mockReleaseBranch] }}
			/>
		</>
	),
	play: expandAll,
};

// Results stored before deletes returned descriptions carry only names.
export const DeletedWithoutDescription: Story = {
	render: (args) => (
		<>
			<MemoryTool
				{...args}
				name="delete_memory"
				args={{ name: mockReleaseDay.name }}
				result={{ deleted: mockReleaseDay.name }}
			/>
			<ConsolidateMemoryTool
				{...args}
				name="consolidate_memory"
				args={{
					delete: [mockReleaseDay.name, mockReleaseBranch.name],
					save: [mockReleaseFreeze],
				}}
				result={{
					deleted: [mockReleaseDay.name, mockReleaseBranch.name],
					count: 1,
				}}
			/>
		</>
	),
	play: expandAll,
};
