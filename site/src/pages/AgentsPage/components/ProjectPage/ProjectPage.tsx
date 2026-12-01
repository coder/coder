import { cn } from "cn";
import type { ChatProject } from "#/api/typesGenerated";
import { ProjectChatsList } from "./ProjectChatsList";
import { ProjectDetailsPanel } from "./ProjectDetailsPanel";
import { ProjectHeaderSection } from "./ProjectHeaderSection";

type ProjectPageProps = {
	readonly project: ChatProject;
	readonly children: React.ReactNode;
};

export const ProjectPage: React.FC<ProjectPageProps> = ({
	project,
	children,
}) => (
	// flex-1 bounds the page to the layout's height, so a long chat list
	// scrolls instead of being clipped. The whole page scrolls on desktop. On
	// mobile the header stays in place as a top bar, as in a chat, and only
	// the content under it scrolls.
	<div className="flex flex-1 flex-col overflow-hidden sm:overflow-auto sm:px-[85.5px] sm:pt-6">
		<div
			className={cn(
				"mx-auto flex w-full max-w-6xl flex-col @container",
				"max-sm:min-h-0 max-sm:flex-1 sm:pb-8",
			)}
		>
			<ProjectHeaderSection key={project.id} project={project} />
			<div className="flex flex-col max-sm:min-h-0 max-sm:flex-1 max-sm:overflow-auto max-sm:px-4 max-sm:pb-8">
				{project.description && (
					<p className="m-0 mt-1 text-sm text-content-secondary wrap-anywhere">
						{project.description}
					</p>
				)}
				<div className="mt-24 flex flex-col gap-14">
					{children}
					{/* Columns follow the page width rather than the viewport, which
					    the agents sidebar narrows. */}
					<div className="grid grid-cols-1 gap-8 @4xl:grid-cols-[minmax(0,554fr)_minmax(0,310fr)]">
						<ProjectChatsList project={project} />
						<ProjectDetailsPanel project={project} />
					</div>
				</div>
			</div>
		</div>
	</div>
);
