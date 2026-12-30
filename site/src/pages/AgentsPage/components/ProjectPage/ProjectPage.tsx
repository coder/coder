import { cn } from "cn";
import { ChevronDownIcon } from "lucide-react";
import { useState } from "react";
import type { ChatProject } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import {
	Collapsible,
	CollapsibleContent,
	CollapsibleTrigger,
} from "#/components/Collapsible/Collapsible";
import { useMediaQuery } from "#/hooks/useMediaQuery";
import { mobileViewportMediaQuery } from "#/utils/mobile";
import { NewChatFab } from "../NewChatFab";
import { ProjectChatsList } from "./ProjectChatsList";
import { ProjectDetailsPanel } from "./ProjectDetailsPanel";
import { ProjectHeaderSection } from "./ProjectHeaderSection";

type ProjectPageProps = {
	readonly project: ChatProject;
	readonly children: React.ReactNode;
	readonly hideTitleOnMobile?: boolean;
	readonly onNewChat?: () => void;
	readonly onNewChatPointerActivation?: () => void;
};

export const ProjectPage: React.FC<ProjectPageProps> = ({
	project,
	children,
	hideTitleOnMobile,
	onNewChat,
	onNewChatPointerActivation,
}) => {
	const isMobileViewport = useMediaQuery(mobileViewportMediaQuery);
	const [isDetailsExpanded, setIsDetailsExpanded] = useState(false);

	if (isMobileViewport) {
		return (
			<div
				className={cn(
					"relative flex min-h-0 flex-1 flex-col overflow-hidden",
					hideTitleOnMobile && "pt-12",
				)}
			>
				<div className="mx-auto w-full max-w-6xl shrink-0 px-4">
					<ProjectHeaderSection
						project={project}
						hideTitleOnMobile={hideTitleOnMobile}
					/>
					{project.description && (
						<p className="m-0 mt-1 text-sm text-content-secondary wrap-anywhere">
							{project.description}
						</p>
					)}
					<Collapsible
						open={isDetailsExpanded}
						onOpenChange={setIsDetailsExpanded}
					>
						<CollapsibleTrigger asChild>
							<Button
								variant="subtle"
								className="h-9 w-full justify-between px-0 text-content-secondary"
							>
								Project details
								<ChevronDownIcon
									className={cn(
										"size-4 transition-transform",
										isDetailsExpanded && "rotate-180",
									)}
								/>
							</Button>
						</CollapsibleTrigger>
						<CollapsibleContent className="pb-3">
							<ProjectDetailsPanel project={project} />
						</CollapsibleContent>
					</Collapsible>
				</div>
				<ProjectChatsList project={project} />
				{onNewChat && (
					<NewChatFab
						onPointerActivation={onNewChatPointerActivation}
						onClick={onNewChat}
					/>
				)}
			</div>
		);
	}

	return (
		<div className="flex flex-1 flex-col overflow-hidden sm:overflow-auto sm:px-[85.5px] sm:pt-6">
			<div className="mx-auto flex w-full max-w-6xl flex-col @container sm:pb-8">
				<ProjectHeaderSection project={project} />
				{project.description && (
					<p className="m-0 mt-1 text-sm text-content-secondary wrap-anywhere">
						{project.description}
					</p>
				)}
				<div className="mt-24 flex flex-col gap-14">
					{children}
					<div className="grid grid-cols-1 gap-8 @4xl:grid-cols-[minmax(0,554fr)_minmax(0,310fr)]">
						<ProjectChatsList project={project} />
						<ProjectDetailsPanel project={project} />
					</div>
				</div>
			</div>
		</div>
	);
};
