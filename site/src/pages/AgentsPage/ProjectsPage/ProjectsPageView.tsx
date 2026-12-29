import { cn } from "cn";
import { PlusIcon } from "lucide-react";
import type { ChatProjectWithSummary } from "#/api/queries/chatProjects";
import type { ChatProject } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import {
	Tabs,
	TabsContent,
	TabsList,
	TabsTrigger,
} from "#/components/Tabs/Tabs";
import { useMediaQuery } from "#/hooks/useMediaQuery";
import { belowMdViewportMediaQuery } from "#/utils/mobile";
import { AgentPageTitleBar } from "../components/AgentPageTitleBar";
import { buildAgentProjectPath } from "../utils/navigation";
import { ProjectCard } from "./ProjectCard";

type ProjectsTab = "yours" | "shared";

export type ProjectsByTab = Readonly<
	Record<ProjectsTab, readonly ChatProjectWithSummary[]>
>;

type ProjectAction = (
	project: ChatProject,
	returnFocusTo: HTMLElement | null,
) => void;

type ProjectsPageViewProps = {
	readonly tab: ProjectsTab;
	readonly onTabChange: (tab: ProjectsTab) => void;
	readonly projects: ProjectsByTab | undefined;
	readonly error: unknown;
	readonly onRetry: () => void;
	readonly projectLinkSearch: string;
	readonly newProjectButtonRef: React.Ref<HTMLButtonElement>;
	readonly onCreateProject: () => void;
	readonly onPin: (project: ChatProject) => void;
	readonly onUnpin: (project: ChatProject) => void;
	readonly pendingPinIds: ReadonlySet<string>;
	readonly onEdit: ProjectAction;
	readonly onDelete: ProjectAction;
};

export const ProjectsPageView: React.FC<ProjectsPageViewProps> = ({
	tab,
	onTabChange,
	projects,
	error,
	onRetry,
	projectLinkSearch,
	newProjectButtonRef,
	onCreateProject,
	onPin,
	onUnpin,
	pendingPinIds,
	onEdit,
	onDelete,
}) => {
	const isMobile = useMediaQuery(belowMdViewportMediaQuery);
	const summaries = projects?.[tab];
	let body: React.ReactNode = null;
	if (summaries && summaries.length > 0) {
		body = (
			<ProjectGrid>
				{summaries.map((summary) => (
					<ProjectCard
						key={summary.project.id}
						summary={summary}
						to={{
							pathname: buildAgentProjectPath({
								projectId: summary.project.id,
							}),
							search: projectLinkSearch,
						}}
						onPin={() => onPin(summary.project)}
						onUnpin={() => onUnpin(summary.project)}
						pinPending={pendingPinIds.has(summary.project.id)}
						onEdit={(returnFocusTo) => onEdit(summary.project, returnFocusTo)}
						onDelete={(returnFocusTo) =>
							onDelete(summary.project, returnFocusTo)
						}
					/>
				))}
			</ProjectGrid>
		);
	} else if (summaries && tab === "yours") {
		body = (
			<EmptyProjects
				title="No projects yet"
				description="Projects group related chats and give each one shared instructions, skills, and memory."
			>
				{!isMobile && (
					<Button variant="outline" onClick={onCreateProject}>
						<PlusIcon />
						New project
					</Button>
				)}
			</EmptyProjects>
		);
	} else if (summaries) {
		body = (
			<EmptyProjects
				title="No shared projects yet"
				description="Projects that other users share with you appear here."
			/>
		);
	} else if (!error) {
		body = (
			<ProjectGrid role="status">
				<span className="sr-only">Loading projects</span>
				{Array.from({ length: 6 }, (_, index) => (
					<Skeleton key={index} className="h-44 rounded-lg" />
				))}
			</ProjectGrid>
		);
	}

	return (
		// On mobile the header stays in place as a top bar, as on a project
		// page, and only the tabs under it scroll.
		<div className="relative flex min-h-0 flex-1 flex-col overflow-hidden md:overflow-auto md:px-[85.5px] md:pt-6">
			<div className="mx-auto flex w-full max-w-6xl flex-col @container max-md:min-h-0 max-md:flex-1 md:gap-6 md:pb-8">
				<ProjectsPageHeader
					isMobile={isMobile}
					newProjectButtonRef={newProjectButtonRef}
					onCreateProject={onCreateProject}
				/>
				<Tabs
					className="max-md:flex-1 max-md:overflow-auto max-md:px-4 max-md:pt-2 max-md:pb-16"
					value={tab}
					// Tab changes push history entries, so arrow-key focus must not.
					activationMode="manual"
					onValueChange={(value) =>
						onTabChange(value === "shared" ? "shared" : "yours")
					}
				>
					<TabsList>
						<TabsTrigger value="yours">Your projects</TabsTrigger>
						<TabsTrigger value="shared">Shared with you</TabsTrigger>
					</TabsList>
					{/* One panel serves both tabs; only the selected one mounts. */}
					<TabsContent value={tab} className="pt-6">
						{Boolean(error) && (
							<ErrorAlert
								error={error}
								showDebugDetail={false}
								className="mb-6"
								actions={
									<Button size="sm" variant="outline" onClick={onRetry}>
										Retry
									</Button>
								}
							/>
						)}
						{body}
					</TabsContent>
				</Tabs>
			</div>
		</div>
	);
};

type ProjectsPageHeaderProps = {
	isMobile: boolean;
	newProjectButtonRef: React.Ref<HTMLButtonElement>;
	onCreateProject: () => void;
};

const ProjectsPageHeader: React.FC<ProjectsPageHeaderProps> = ({
	isMobile,
	newProjectButtonRef,
	onCreateProject,
}) => {
	const newProjectButton = (
		<Button
			ref={newProjectButtonRef}
			variant="outline"
			size={isMobile ? "sm" : "lg"}
			onClick={onCreateProject}
			className={cn(isMobile && "absolute right-4 bottom-4 z-20")}
		>
			<PlusIcon />
			New project
		</Button>
	);

	return (
		<>
			{isMobile ? (
				<div aria-hidden="true" className="h-12 shrink-0 md:hidden" />
			) : (
				<AgentPageTitleBar className="flex items-center justify-between gap-4">
					<h1 className="m-0 text-2xl font-semibold text-content-primary">
						Projects
					</h1>
					{newProjectButton}
				</AgentPageTitleBar>
			)}
			{isMobile && newProjectButton}
		</>
	);
};

const ProjectGrid: React.FC<React.ComponentProps<"div">> = (props) => (
	<div
		className="grid grid-cols-1 gap-4 @xl:grid-cols-2 @4xl:grid-cols-3"
		{...props}
	/>
);

type EmptyProjectsProps = {
	readonly title: string;
	readonly description: string;
	readonly children?: React.ReactNode;
};

const EmptyProjects: React.FC<EmptyProjectsProps> = ({
	title,
	description,
	children,
}) => (
	<div className="flex flex-col items-center gap-2 px-6 py-16 text-center">
		<div aria-hidden="true" className="mb-2 grid grid-cols-2 gap-1.5">
			{Array.from({ length: 4 }, (_, index) => (
				<div
					key={index}
					className="size-6 rounded-md border border-solid border-border"
				/>
			))}
		</div>
		<h2 className="m-0 text-base font-medium text-content-primary">{title}</h2>
		<p className="m-0 max-w-md text-sm text-content-secondary">{description}</p>
		{children && <div className="mt-4">{children}</div>}
	</div>
);
