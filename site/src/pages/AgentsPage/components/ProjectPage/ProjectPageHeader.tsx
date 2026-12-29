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
	<AgentPageTitleBar className="flex min-w-0 items-center gap-1.5 md:gap-3">
		<div className="flex shrink-0 items-center justify-center md:size-7 md:rounded-md md:border md:bg-surface-secondary">
			<ChatProjectIcon project={project} className="size-4" />
		</div>
		<div className="flex min-w-0 flex-1 items-center gap-1.5 md:flex-none md:gap-4">
			<h1 className="m-0 min-w-0 truncate text-sm text-content-primary md:text-2xl md:font-semibold">
				{project.name}
			</h1>
			{actions}
		</div>
	</AgentPageTitleBar>
);
