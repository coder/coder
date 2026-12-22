import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { expect, fn, userEvent } from "storybook/test";
import { MockSkills } from "#/testHelpers/skills";
import { resolveSkillTriggers } from "../../utils/skillAliases";
import { filterSkillsByQuery } from "../../utils/skills";
import { COMPACT_SLASH_COMMAND } from "../../utils/slashCommands";
import {
	createCommandMenuItem,
	type SkillMetadata,
	SkillsTriggerMenu,
} from "./SkillsTriggerMenu";
import { findVisibleText } from "./storyHelpers";

const mockWorkspaceSkills: SkillMetadata[] = [
	{
		name: "test-runner",
		description: "Run the workspace test command.",
	},
	{
		name: "workspace-docs",
		description: "Use repository documentation conventions.",
	},
];

const mockOrganizationSkills: SkillMetadata[] = [
	{
		name: "release-notes",
		description: "Write release notes in the organization style.",
	},
];

const mockProjectSkills: SkillMetadata[] = [
	{
		name: "project-conventions",
		description: "Follow the conventions of this project.",
	},
];

const mockPersonalSkillItems = resolveSkillTriggers([
	{ source: "personal", skills: MockSkills },
]);
const compactCommandItem = createCommandMenuItem(COMPACT_SLASH_COMMAND);
const mockOrganizationSkillItems = resolveSkillTriggers([
	{ source: "org", skills: mockOrganizationSkills },
]);
const mockProjectSkillItems = resolveSkillTriggers([
	{ source: "project", skills: mockProjectSkills },
]);
const mockWorkspaceSkillItems = resolveSkillTriggers([
	{ source: "workspace", skills: mockWorkspaceSkills },
]);

// Provides the composer-box element the menu anchors to, since the
// menu is pinned above its anchor at the anchor's width.
const MenuStoryHarness = (
	args: React.ComponentProps<typeof SkillsTriggerMenu>,
) => {
	const [anchor, setAnchor] = useState<HTMLDivElement | null>(null);
	return (
		<>
			<div
				ref={setAnchor}
				className="mt-64 h-16 w-64 rounded-md border p-2 text-content-secondary text-sm"
			>
				Mock composer
			</div>
			<SkillsTriggerMenu {...args} anchor={anchor} />
		</>
	);
};

const meta: Meta<typeof SkillsTriggerMenu> = {
	title: "components/ChatMessageInput/SkillsTriggerMenu",
	component: SkillsTriggerMenu,
	args: {
		open: true,
		anchor: null,
		query: "",
		commands: [],
		personalSkills: mockPersonalSkillItems,
		organizationSkills: [],
		projectSkills: [],
		workspaceSkills: [],
		organizationSkillsEnabled: false,
		projectSkillsEnabled: false,
		workspaceSkillsEnabled: false,
		isPersonalLoading: false,
		isPersonalError: false,
		isOrganizationLoading: false,
		isOrganizationError: false,
		isProjectLoading: false,
		isProjectError: false,
		isWorkspaceLoading: false,
		onSelectedIndexChange: fn(),
		selectedIndex: 0,
		onSelect: fn(),
		onClose: fn(),
		onEscapeKeyDown: fn(),
	},
	render: (args) => <MenuStoryHarness {...args} />,
	decorators: [
		(Story) => (
			<div className="h-96 p-6">
				<Story />
			</div>
		),
	],
};

export default meta;
type Story = StoryObj<typeof SkillsTriggerMenu>;

export const AllSkillGroups: Story = {
	args: {
		organizationSkills: mockOrganizationSkillItems,
		projectSkills: mockProjectSkillItems,
		workspaceSkills: mockWorkspaceSkillItems,
		organizationSkillsEnabled: true,
		projectSkillsEnabled: true,
		workspaceSkillsEnabled: true,
	},
};

export const OrganizationError: Story = {
	args: {
		organizationSkillsEnabled: true,
		isOrganizationError: true,
	},
};

export const ProjectError: Story = {
	args: {
		projectSkillsEnabled: true,
		isProjectError: true,
	},
};

export const Loading: Story = {
	args: {
		isPersonalLoading: true,
		personalSkills: [],
	},
};

export const OrganizationLoading: Story = {
	args: {
		personalSkills: [],
		organizationSkillsEnabled: true,
		isOrganizationLoading: true,
	},
};

export const ProjectLoading: Story = {
	args: {
		personalSkills: [],
		projectSkillsEnabled: true,
		isProjectLoading: true,
	},
};

export const WorkspaceLoading: Story = {
	args: {
		personalSkills: [],
		workspaceSkillsEnabled: true,
		isWorkspaceLoading: true,
	},
};

export const EmptyWithAllSources: Story = {
	args: {
		personalSkills: [],
		organizationSkillsEnabled: true,
		projectSkillsEnabled: true,
		workspaceSkillsEnabled: true,
	},
};

export const Empty: Story = {
	args: {
		personalSkills: [],
		workspaceSkills: [],
	},
};

export const Filtered: Story = {
	args: {
		query: "rev",
		personalSkills: filterSkillsByQuery(mockPersonalSkillItems, "rev"),
		workspaceSkills: filterSkillsByQuery(mockWorkspaceSkillItems, "rev"),
		workspaceSkillsEnabled: true,
	},
};

const manyPersonalSkillItems = resolveSkillTriggers([
	{
		source: "personal",
		skills: Array.from({ length: 30 }, (_, index) => ({
			name: `skill-${String(index).padStart(2, "0")}`,
			description: "",
		})),
	},
]);

// cmdk scrolls the controlled highlight into view only at mount, so the
// selection must move after mount to exercise the menu's own scrolling.
const SelectionScrollHarness = (
	args: React.ComponentProps<typeof SkillsTriggerMenu>,
) => {
	const [selectedIndex, setSelectedIndex] = useState(args.selectedIndex);
	const firstPersonalSkillIndex = args.commands.length;
	const lastPersonalSkillIndex =
		firstPersonalSkillIndex + args.personalSkills.length - 1;
	const startsAtLastPersonalSkill =
		args.selectedIndex === lastPersonalSkillIndex;
	const [anchor, setAnchor] = useState<HTMLDivElement | null>(null);
	return (
		<>
			<button
				type="button"
				onClick={() =>
					setSelectedIndex(
						startsAtLastPersonalSkill
							? firstPersonalSkillIndex
							: lastPersonalSkillIndex,
					)
				}
			>
				{startsAtLastPersonalSkill
					? "Highlight first skill"
					: "Highlight last skill"}
			</button>
			<div ref={setAnchor} className="mt-96 h-16 w-96" />
			<SkillsTriggerMenu
				{...args}
				anchor={anchor}
				selectedIndex={selectedIndex}
				onSelectedIndexChange={setSelectedIndex}
			/>
		</>
	);
};

export const ScrollsSelectionIntoView: Story = {
	args: {
		personalSkills: manyPersonalSkillItems,
	},
	render: (args) => <SelectionScrollHarness {...args} />,
	play: async ({ canvas }) => {
		await userEvent.click(
			canvas.getByRole("button", { name: "Highlight last skill" }),
		);
	},
};

export const ScrollsGroupHeadingIntoView: Story = {
	...ScrollsSelectionIntoView,
	args: {
		commands: [compactCommandItem],
		personalSkills: manyPersonalSkillItems,
		selectedIndex: manyPersonalSkillItems.length,
	},
	play: async ({ canvas }) => {
		await userEvent.click(
			canvas.getByRole("button", { name: "Highlight first skill" }),
		);
	},
};

export const SelectsByClick: Story = {
	args: {
		onSelect: fn(),
	},
	play: async ({ args }) => {
		await userEvent.click(await findVisibleText("/reviewer"));
		expect(args.onSelect).toHaveBeenCalledTimes(1);
		expect(args.onSelect).toHaveBeenCalledWith(mockPersonalSkillItems[0]);
	},
};

// With no skills configured, the menu still opens to offer the
// built-in commands without any skills group or empty message.
export const CommandsOnly: Story = {
	args: {
		commands: [compactCommandItem],
		personalSkills: [],
	},
};

// Built-in commands render in a separate "Commands" group above
// personal skills and stay selectable alongside them.
export const SelectsCommandByClick: Story = {
	args: {
		commands: [compactCommandItem],
		onSelect: fn(),
	},
	play: async ({ args }) => {
		await userEvent.click(await findVisibleText("/compact"));
		expect(args.onSelect).toHaveBeenCalledTimes(1);
		expect(args.onSelect).toHaveBeenCalledWith(compactCommandItem);
	},
};

// The menu opens above its anchor at the anchor's exact width,
// matching the mobile pinned-above-composer placement (CODAGT-956).
export const OpensAboveAnchorAtAnchorWidth: Story = {};
