import { useQuery } from "react-query";
import { workspaceById } from "#/api/queries/workspaces";
import type { WorkspaceAgent } from "#/api/typesGenerated";
import { Alert } from "#/components/Alert/Alert";
import type { Line } from "#/components/Logs/LogLine";
import { Logs, LogsHeader } from "#/components/Logs/Logs";
import { AgentLogOutput } from "#/modules/resources/AgentLogs/AgentLogLine";
import { useAgentLogs } from "#/modules/resources/useAgentLogs";
import { useChatWorkspace } from "../../../context/ChatWorkspaceContext";
import { getWorkspaceAgent } from "../../ChatConversation/chatHelpers";
import { LogNotice } from "./LogNotice";
import { ToolCall } from "./ToolCall";
import type { ToolStatus } from "./utils";

type WorkspaceAgentLogSectionProps = {
	status: ToolStatus;
	/** Build ID from the completed tool result. */
	buildId?: string;
};

/**
 * Agent startup logs for a start or create call. Renders nothing unless
 * the call's build is the workspace's latest build and that build has
 * started the workspace.
 */
export const WorkspaceAgentLogSection: React.FC<
	WorkspaceAgentLogSectionProps
> = ({ status, buildId }) => {
	const isRunning = status === "running";
	const {
		workspaceId,
		buildId: chatBuildId,
		agentId: chatAgentId,
	} = useChatWorkspace();

	// Updated live by the workspace watch socket; do not poll.
	const workspaceQuery = useQuery({
		...workspaceById(workspaceId ?? ""),
		enabled: Boolean(workspaceId),
	});
	const workspace = workspaceQuery.data;
	const callBuildId = isRunning ? chatBuildId : buildId;
	// The agent lookup searches only the latest build.
	if (
		!workspace ||
		!callBuildId ||
		workspace.latest_build.id !== callBuildId ||
		workspace.latest_build.status !== "running"
	) {
		return null;
	}

	const agent = getWorkspaceAgent(workspace, chatAgentId);
	if (!agent) {
		return isRunning ? <WaitingForAgentStartup /> : null;
	}

	return (
		<AgentStartupLogs
			key={agent.id}
			agent={agent}
			workspaceId={workspace.id}
			isCallRunning={isRunning}
		/>
	);
};

type AgentStartupLogsProps = {
	agent: WorkspaceAgent;
	workspaceId: string;
	isCallRunning: boolean;
};

const AgentStartupLogs: React.FC<AgentStartupLogsProps> = ({
	agent,
	workspaceId,
	isCallRunning,
}) => {
	const logs = useAgentLogs({ agentId: agent.id, workspaceId });

	const lines = logs.map<Line>((log) => ({
		id: log.id,
		time: log.created_at,
		output: log.output,
		level: log.level,
		sourceId: log.source_id,
	}));

	return (
		<>
			{agent.logs_overflowed && (
				<Alert severity="warning" className="mt-1.5">
					Startup logs exceeded the max size of 1MB, and will not continue to be
					written to the database. Logs will continue to be written to the{" "}
					<code>/tmp/coder-startup-script.log</code> file in the workspace.
				</Alert>
			)}
			{lines.length === 0 && isCallRunning && <WaitingForAgentStartup />}
			{lines.length > 0 && (
				<ToolCall.Scrollable
					className="mt-1.5 rounded-md border text-2xs"
					viewportClassName="max-h-64"
					ariaLabel="Workspace agent startup log"
					followEnd
				>
					<div className="font-mono">
						<LogsHeader title="Agent startup" detail={agent.name} />
						<Logs
							lines={lines}
							LineOutput={AgentLogOutput}
							className="min-h-0"
						/>
					</div>
				</ToolCall.Scrollable>
			)}
		</>
	);
};

const WaitingForAgentStartup: React.FC = () => (
	<LogNotice icon="loading">
		Waiting for workspace agent startup to complete…
	</LogNotice>
);
