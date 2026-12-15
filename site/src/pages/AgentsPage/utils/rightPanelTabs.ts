import type {
	Workspace,
	WorkspaceAgent,
	WorkspaceAgentPortShareProtocol,
} from "#/api/typesGenerated";
import {
	AGENT_BROWSER_APP_SLUG,
	isWorkspaceAppEmbeddable,
} from "#/modules/apps/apps";
import { findWorkspaceAppWithAgent } from "#/modules/apps/workspaceApps";
import { canShowPortForwarding } from "#/modules/resources/usePortsData";
import {
	findWorkspaceAgent,
	getMatchingAgentOrFirst,
	getWorkspaceAgents,
} from "#/utils/workspace";

/**
 * Built-in panels that the user shows or hides from the add-tab dropdown.
 * Each one can appear at most once, so the tab ID is the panel ID.
 */
export const singletonRightPanelTabIds = [
	"browser",
	"desktop",
	"debug",
] as const;

export type SingletonRightPanelTabId =
	(typeof singletonRightPanelTabIds)[number];

export function isSingletonRightPanelTabId(
	value: unknown,
): value is SingletonRightPanelTabId {
	return singletonRightPanelTabIds.some((id) => id === value);
}

export type PortSelection = {
	label: string;
	port: number;
	protocol: WorkspaceAgentPortShareProtocol;
};

export type UserRightPanelTab =
	| {
			id: string;
			kind: "terminal";
			label?: string;
			reconnectionToken: string;
			/**
			 * Command run when the PTY session is first created. The backend only
			 * runs it for a fresh reconnect token, so reattaching does not re-run it.
			 */
			initialCommand?: string;
			/** ID of the command app that opened this terminal, used to dedupe tabs. */
			sourceAppId?: string;
	  }
	| {
			id: string;
			kind: "workspace_app";
			label: string;
			appId: string;
			agentId: string;
	  }
	| {
			id: string;
			kind: "port";
			label: string;
			agentId: string;
			port: number;
			protocol: WorkspaceAgentPortShareProtocol;
	  }
	| {
			id: string;
			kind: "preview";
			label: string;
			workspaceId: string;
			agentName: string;
			slug: string;
			urlPath?: string;
			/**
			 * Automatic opens restrict dialogs and downloads. Manual opens and
			 * toolbar grants clear the restriction.
			 */
			autoOpened?: boolean;
	  };

/** A preview tab before it has an ID. */
export type NewPreviewTab = Omit<
	Extract<UserRightPanelTab, { kind: "preview" }>,
	"id"
>;

/** Keeps tab identity, selection and frame reloads consistent across batched opens. */
export type RightPanelTabState = {
	userRightPanelTabs: UserRightPanelTab[];
	sidebarTabId: string | null;
	/** Not persisted: each frame mounts fresh on page load. */
	previewReloadCounts: Record<string, number>;
};

/**
 * Replaces and reloads a matching tab to show the latest preview. A background
 * open leaves the selected tab unchanged so it doesn't interrupt the user.
 */
export function openPreviewTab(
	state: RightPanelTabState,
	preview: Extract<UserRightPanelTab, { kind: "preview" }>,
	{ activate }: { activate: boolean },
): RightPanelTabState {
	const existing = state.userRightPanelTabs.find(
		(tab) =>
			tab.kind === "preview" &&
			tab.workspaceId === preview.workspaceId &&
			tab.agentName === preview.agentName &&
			tab.slug === preview.slug &&
			tab.urlPath === preview.urlPath,
	);
	if (!activate && existing?.id === state.sidebarTabId) {
		return state;
	}
	const id = existing?.id ?? preview.id;
	return {
		sidebarTabId: activate ? id : state.sidebarTabId,
		userRightPanelTabs: existing
			? state.userRightPanelTabs.map((tab) =>
					tab.id === id ? { ...preview, id } : tab,
				)
			: [...state.userRightPanelTabs, preview],
		previewReloadCounts: existing
			? {
					...state.previewReloadCounts,
					[id]: (state.previewReloadCounts[id] ?? 0) + 1,
				}
			: state.previewReloadCounts,
	};
}

type ValidateUserRightPanelTabsOptions = {
	workspace: Workspace | undefined;
	workspaceAgent: WorkspaceAgent | undefined;
	wildcardHostname: string;
	openPreviewEnabled: boolean;
};

function isOptionalString(value: unknown): boolean {
	return value === undefined || typeof value === "string";
}

export function isUserRightPanelTab(
	value: unknown,
): value is UserRightPanelTab {
	if (typeof value !== "object" || value === null) {
		return false;
	}
	const record = value as Record<string, unknown>;
	if (typeof record.id !== "string") {
		return false;
	}

	if (record.kind === "terminal") {
		return (
			typeof record.reconnectionToken === "string" &&
			isOptionalString(record.label) &&
			isOptionalString(record.initialCommand) &&
			isOptionalString(record.sourceAppId)
		);
	}

	if (record.kind === "workspace_app") {
		return (
			typeof record.label === "string" &&
			typeof record.appId === "string" &&
			typeof record.agentId === "string"
		);
	}

	if (record.kind === "port") {
		return (
			typeof record.label === "string" &&
			typeof record.agentId === "string" &&
			typeof record.port === "number" &&
			Number.isInteger(record.port) &&
			record.port >= 1 &&
			record.port <= 65535 &&
			(record.protocol === "http" || record.protocol === "https")
		);
	}

	if (record.kind === "preview") {
		return (
			typeof record.label === "string" &&
			typeof record.workspaceId === "string" &&
			typeof record.agentName === "string" &&
			record.agentName !== "" &&
			typeof record.slug === "string" &&
			isOptionalString(record.urlPath) &&
			(record.autoOpened === undefined ||
				typeof record.autoOpened === "boolean")
		);
	}

	return false;
}

export function validateUserRightPanelTabs(
	tabs: readonly UserRightPanelTab[],
	{
		workspace,
		workspaceAgent,
		wildcardHostname,
		openPreviewEnabled,
	}: ValidateUserRightPanelTabsOptions,
): UserRightPanelTab[] {
	return tabs.filter((tab) => {
		if (tab.kind === "terminal") {
			return workspace !== undefined && workspaceAgent !== undefined;
		}

		if (!workspace) {
			return false;
		}

		if (tab.kind === "preview") {
			const hasAgents = getWorkspaceAgents(workspace).length > 0;
			return (
				openPreviewEnabled &&
				tab.workspaceId === workspace.id &&
				(!hasAgents ||
					getMatchingAgentOrFirst(workspace, tab.agentName) !== undefined)
			);
		}

		if (tab.kind === "workspace_app") {
			const app = findWorkspaceAppWithAgent(workspace, tab.agentId, tab.appId);
			// agent-browser already has the built-in Browser tab.
			return (
				app !== undefined &&
				app.slug !== AGENT_BROWSER_APP_SLUG &&
				isWorkspaceAppEmbeddable(app)
			);
		}

		// Mirror the add-menu gate so a persisted port tab disappears when
		// the agent stops exposing the port forwarding helper.
		const agent = findWorkspaceAgent(workspace, tab.agentId);
		return (
			agent !== undefined && canShowPortForwarding(agent, wildcardHostname)
		);
	});
}
