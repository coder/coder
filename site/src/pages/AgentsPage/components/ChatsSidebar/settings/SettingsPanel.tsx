import { cn } from "cn";
import {
	ArrowLeftIcon,
	ArrowUpRightIcon,
	BotIcon,
	KeyIcon,
	PlugIcon,
	ReceiptTextIcon,
	Settings2Icon,
	ShrinkIcon,
	UserIcon,
} from "lucide-react";
import { Link, type Location } from "react-router";
import { Button } from "#/components/Button/Button";
import { LeftSidebarToggle } from "../LeftSidebarToggle";
import { SettingsNavItem } from "./SettingsNavItem";

type SettingsPanelProps = {
	readonly isSettingsPanel: boolean;
	readonly settingsSection: string | undefined;
	readonly showApiKeysItem: boolean;
	readonly isPersonalModelOverridesEnabled: boolean;
	readonly canManageAgentSettings: boolean;
	readonly location: Location;
	readonly onCollapse?: () => void;
};

type AgentSettingsNavigationItem = Readonly<{
	icon: React.FC<{ className?: string }>;
	label: string;
	active: boolean;
	to: string;
	state?: unknown;
	trailingIcon?: React.FC<{ className?: string }>;
}>;

/** Returns the agent settings links available in the sidebar. */
export const getAgentSettingsNavigationItems = ({
	settingsSection,
	showApiKeysItem,
	isPersonalModelOverridesEnabled,
	canManageAgentSettings,
	state,
}: {
	settingsSection: string | undefined;
	showApiKeysItem: boolean;
	isPersonalModelOverridesEnabled: boolean;
	canManageAgentSettings: boolean;
	state?: unknown;
}): AgentSettingsNavigationItem[] => [
	{
		icon: UserIcon,
		label: "General",
		active: !settingsSection || settingsSection === "general",
		to: "/agents/settings/general",
		state,
	},
	...(isPersonalModelOverridesEnabled
		? [
				{
					icon: BotIcon,
					label: "Agents",
					active: settingsSection === "user-agents",
					to: "/agents/settings/user-agents",
					state,
				},
			]
		: []),
	{
		icon: ReceiptTextIcon,
		label: "Skills",
		active: settingsSection === "skills",
		to: "/agents/settings/skills",
		state,
	},
	{
		icon: PlugIcon,
		label: "MCP connections",
		active: settingsSection === "mcp-connections",
		to: "/agents/settings/mcp-connections",
		state,
	},
	{
		icon: ShrinkIcon,
		label: "Compaction",
		active: settingsSection === "compaction",
		to: "/agents/settings/compaction",
		state,
	},
	...(showApiKeysItem
		? [
				{
					icon: KeyIcon,
					label: "Secrets (API keys)",
					active: settingsSection === "api-keys",
					to: "/agents/settings/api-keys",
					state,
				},
			]
		: []),
	...(canManageAgentSettings
		? [
				{
					icon: Settings2Icon,
					label: "Manage agents",
					active: false,
					to: "/ai/settings/coder-agents",
					trailingIcon: ArrowUpRightIcon,
				},
			]
		: []),
];

/** Provides navigation and return controls for the Agents settings panel. */
export const SettingsPanel: React.FC<SettingsPanelProps> = ({
	isSettingsPanel,
	settingsSection,
	showApiKeysItem,
	isPersonalModelOverridesEnabled,
	canManageAgentSettings,
	location,
	onCollapse,
}) => {
	return (
		<div
			className={cn(
				"absolute inset-0 flex flex-col sm:transition-transform sm:duration-200 sm:ease-in-out",
				!isSettingsPanel && "translate-x-full",
			)}
			aria-hidden={!isSettingsPanel}
			inert={!isSettingsPanel ? true : undefined}
		>
			<div className="border-b px-2 pb-2 pt-3 sm:pt-1">
				<div className="relative flex items-center">
					<span className="pointer-events-none absolute inset-0 flex items-center justify-center text-sm text-content-primary">
						Settings
					</span>
					<Button
						asChild
						variant="subtle"
						size="icon"
						aria-label="Back to agents"
						className="relative z-10 size-7 min-w-0 text-content-secondary hover:text-content-primary"
					>
						<Link to={(location.state as { from?: string })?.from || "/agents"}>
							<ArrowLeftIcon />
						</Link>
					</Button>
					<div className="flex-1" />
					{onCollapse && (
						<LeftSidebarToggle
							isOpen
							onToggle={onCollapse}
							className="relative z-10 hidden sm:inline-flex"
						/>
					)}
				</div>
			</div>
			<nav className="flex flex-col gap-0.5 px-2 py-2">
				{getAgentSettingsNavigationItems({
					settingsSection,
					showApiKeysItem,
					isPersonalModelOverridesEnabled,
					canManageAgentSettings,
					state: location.state,
				}).map((item) => (
					<SettingsNavItem
						active={item.active}
						icon={item.icon}
						key={item.label}
						label={item.label}
						state={item.state}
						to={item.to}
						trailingIcon={item.trailingIcon}
					/>
				))}
			</nav>
		</div>
	);
};
