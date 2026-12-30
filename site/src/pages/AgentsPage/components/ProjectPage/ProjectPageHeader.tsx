import { cn } from "cn";
import type { ChatProject } from "#/api/typesGenerated";
import { AgentPageTitleBar } from "../AgentPageTitleBar";
import { ChatProjectIcon } from "../ChatProjectIcon";

type ProjectPageHeaderProps = {
	readonly project: ChatProject;
	readonly actions?: React.ReactNode;
	readonly hideTitleOnMobile?: boolean;
};

export const ProjectPageHeader: React.FC<ProjectPageHeaderProps> = ({
	project,
	actions,
	hideTitleOnMobile = false,
}) => (
	<AgentPageTitleBar
		className={cn(
			"flex min-w-0 items-center gap-1.5 md:gap-3",
			hideTitleOnMobile && !actions && "hidden md:flex",
		)}
	>
		<div
			className={cn(
				"flex shrink-0 items-center justify-center md:size-7 md:rounded-md md:border md:bg-surface-secondary",
				hideTitleOnMobile && "hidden md:flex",
			)}
		>
			<ChatProjectIcon project={project} className="size-4" />
		</div>
		<div
			className={cn(
				"flex min-w-0 flex-1 items-center gap-1.5 md:flex-none md:gap-4",
				hideTitleOnMobile && "md:flex-none",
			)}
		>
			<h1
				className={cn(
					"m-0 min-w-0 truncate text-sm text-content-primary md:text-2xl md:font-semibold",
					hideTitleOnMobile && "hidden md:block",
				)}
			>
				{project.name}
			</h1>
			{actions && (
				<div className={cn(hideTitleOnMobile && "ml-auto md:ml-0")}>
					{actions}
				</div>
			)}
		</div>
	</AgentPageTitleBar>
);
