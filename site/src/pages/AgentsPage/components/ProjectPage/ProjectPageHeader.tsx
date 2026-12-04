import { cn } from "cn";
import type { ChatProject } from "#/api/typesGenerated";
import { ChatProjectIcon } from "../ChatProjectIcon";

type ProjectPageHeaderProps = {
	readonly project: ChatProject;
	readonly actions?: React.ReactNode;
};

export const ProjectPageHeader: React.FC<ProjectPageHeaderProps> = ({
	project,
	actions,
}) => (
	<header
		className={cn(
			"flex min-w-0 items-center gap-3",
			// On mobile this row is the page's top bar. AgentPageHeader floats
			// its back link over it, so the height and left padding follow that
			// row: py-1.5 around a size-7 link, after px-4 and before gap-2.
			"max-sm:h-10 max-sm:shrink-0 max-sm:pr-4 max-sm:pl-13",
		)}
	>
		<div className="flex size-7 shrink-0 items-center justify-center rounded-md border bg-surface-secondary">
			<ChatProjectIcon project={project} className="size-4" />
		</div>
		<div className="flex min-w-0 items-center gap-4">
			<h1 className="m-0 min-w-0 truncate text-2xl font-semibold text-content-primary">
				{project.name}
			</h1>
			{actions}
		</div>
	</header>
);
