import type { ChatProject } from "#/api/typesGenerated";
import { AgentPageTitleBar } from "../AgentPageTitleBar";
import { ChatProjectIcon } from "../ChatProjectIcon";

type ProjectPageHeaderProps = {
	readonly project: ChatProject;
	readonly actions?: React.ReactNode;
};

export const ProjectPageHeader: React.FC<ProjectPageHeaderProps> = ({
	project,
	actions,
}) => (
	<AgentPageTitleBar className="flex min-w-0 items-center gap-3">
		<div className="flex size-7 shrink-0 items-center justify-center rounded-md border bg-surface-secondary">
			<ChatProjectIcon project={project} className="size-4" />
		</div>
		<div className="flex min-w-0 items-center gap-4">
			<h1 className="m-0 min-w-0 truncate text-2xl font-semibold text-content-primary">
				{project.name}
			</h1>
			{actions}
		</div>
	</AgentPageTitleBar>
);
