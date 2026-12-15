import type * as TypesGen from "#/api/typesGenerated";
import { findWorkspaceAppWithAgent } from "#/modules/apps/workspaceApps";
import { findWorkspaceAgent, getMatchingAgentOrFirst } from "#/utils/workspace";
import type { UserRightPanelTab } from "../../utils/rightPanelTabs";
import { useCloseTab } from "../ChatsSidebar/tabs/SidebarTabView";
import { TerminalPanel } from "../TerminalPanel";
import { AppPanel } from "./AppPanel";
import { PortPreviewPanel } from "./PortPreviewPanel";
import { PreviewPanel } from "./PreviewPanel";

type UserTabPanelProps = {
	tab: UserRightPanelTab;
	chatId: string;
	workspace: TypesGen.Workspace | undefined;
	workspaceAgent: TypesGen.WorkspaceAgent | undefined;
	wildcardHostname: string;
	isPending: boolean;
	/** For a preview tab, changing it loads the preview again. */
	previewReloadCount: number;
	onAllowDialogsAndDownloads: (() => void) | undefined;
	canAutoFocus: boolean;
	onTerminalReady: (tabId: string) => void;
	onTerminalShellExit: (
		tabId: string,
		hadFocus: boolean,
		nextActiveTabId: string | undefined,
	) => void;
};

/**
 * Renders a terminal, workspace app, port, or preview tab.
 */
export const UserTabPanel: React.FC<UserTabPanelProps> = ({
	tab,
	chatId,
	workspace,
	workspaceAgent,
	wildcardHostname,
	isPending,
	previewReloadCount,
	onAllowDialogsAndDownloads,
	canAutoFocus,
	onTerminalReady,
	onTerminalShellExit,
}) => {
	const closeTab = useCloseTab();
	if (!workspace) {
		return null;
	}

	switch (tab.kind) {
		case "terminal":
			return workspaceAgent ? (
				<TerminalPanel
					chatId={chatId}
					reconnectionToken={tab.reconnectionToken}
					initialCommand={tab.initialCommand}
					isPending={isPending}
					canAutoFocus={canAutoFocus}
					onReady={() => onTerminalReady(tab.id)}
					onShellExit={(hadFocus) => {
						const nextActiveTabId = closeTab(tab.id);
						onTerminalShellExit(tab.id, hadFocus, nextActiveTabId);
					}}
					workspace={workspace}
					workspaceAgent={workspaceAgent}
				/>
			) : null;
		// validateUserRightPanelTabs already dropped invalid tabs, so these
		// lookups only narrow types.
		case "workspace_app": {
			const app = findWorkspaceAppWithAgent(workspace, tab.agentId, tab.appId);

			if (!app) {
				return null;
			}

			return <AppPanel workspace={workspace} app={app} />;
		}
		case "port": {
			const agent = findWorkspaceAgent(workspace, tab.agentId);

			if (!agent) {
				return null;
			}

			return (
				<PortPreviewPanel
					workspace={workspace}
					agent={agent}
					host={wildcardHostname}
					tab={tab}
				/>
			);
		}
		case "preview": {
			const agent = getMatchingAgentOrFirst(workspace, tab.agentName);

			return (
				<PreviewPanel
					workspace={workspace}
					agent={agent}
					tab={tab}
					reloadCount={previewReloadCount}
					onAllowDialogsAndDownloads={onAllowDialogsAndDownloads}
				/>
			);
		}
		default: {
			const _exhaustive: never = tab;
			return _exhaustive;
		}
	}
};
