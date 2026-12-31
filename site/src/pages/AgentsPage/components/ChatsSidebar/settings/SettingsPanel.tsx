import { cn } from "cn";
import {
	ArrowLeftIcon,
	ArrowUpRightIcon,
	BotIcon,
	KeyIcon,
	PlugIcon,
	RadioTowerIcon,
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
	readonly showMCPEventsItem: boolean;
	readonly isPersonalModelOverridesEnabled: boolean;
	readonly canManageAgentSettings: boolean;
	readonly location: Location;
	readonly onCollapse?: () => void;
};

export const SettingsPanel: React.FC<SettingsPanelProps> = ({
	isSettingsPanel,
	settingsSection,
	showApiKeysItem,
	showMCPEventsItem,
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
				<SettingsNavItem
					icon={UserIcon}
					label="General"
					active={!settingsSection || settingsSection === "general"}
					to="/agents/settings/general"
					state={location.state}
				/>
				{isPersonalModelOverridesEnabled && (
					<SettingsNavItem
						icon={BotIcon}
						label="Agents"
						active={settingsSection === "user-agents"}
						to="/agents/settings/user-agents"
						state={location.state}
					/>
				)}
				<SettingsNavItem
					icon={ReceiptTextIcon}
					label="Skills"
					active={settingsSection === "skills"}
					to="/agents/settings/skills"
					state={location.state}
				/>
				<SettingsNavItem
					icon={PlugIcon}
					label="MCP connections"
					active={settingsSection === "mcp-connections"}
					to="/agents/settings/mcp-connections"
					state={location.state}
				/>
				{showMCPEventsItem && (
					<SettingsNavItem
						icon={RadioTowerIcon}
						label="MCP events"
						active={settingsSection === "mcp-events"}
						to="/agents/settings/mcp-events"
						state={location.state}
					/>
				)}
				<SettingsNavItem
					icon={ShrinkIcon}
					label="Compaction"
					active={settingsSection === "compaction"}
					to="/agents/settings/compaction"
					state={location.state}
				/>
				{showApiKeysItem && (
					<SettingsNavItem
						icon={KeyIcon}
						label="Secrets (API keys)"
						active={settingsSection === "api-keys"}
						to="/agents/settings/api-keys"
						state={location.state}
					/>
				)}
				{canManageAgentSettings && (
					<SettingsNavItem
						icon={Settings2Icon}
						label="Manage agents"
						active={false}
						to="/ai/settings/coder-agents"
						trailingIcon={ArrowUpRightIcon}
					/>
				)}
			</nav>
		</div>
	);
};
