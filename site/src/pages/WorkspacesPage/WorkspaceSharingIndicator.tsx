import { cn } from "cn";
import { UsersIcon } from "lucide-react";
import { useId } from "react";
import type { SharedWorkspaceActor } from "#/api/typesGenerated";
import { Badge } from "#/components/Badge/Badge";
import { Link } from "#/components/Link/Link";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";

type WorkspaceSharingIndicatorProps = {
	sharedWith: readonly SharedWorkspaceActor[];
	/** The "Change permissions" link is hidden when this is undefined. */
	settingsPath: string | undefined;
};

export const WorkspaceSharingIndicator: React.FC<
	WorkspaceSharingIndicatorProps
> = ({ sharedWith, settingsPath }) => {
	const headingId = useId();
	// Sort by type (users then groups) and then alphabetically by name.
	const sortedActors = [...sharedWith].sort((a, b) => {
		if (a.actor_type !== b.actor_type) {
			return a.actor_type === "user" ? -1 : 1;
		}
		return a.name.localeCompare(b.name);
	});

	return (
		<Tooltip interactive>
			<TooltipTrigger
				aria-label="Workspace permissions"
				// The 24px target (WCAG 2.5.8) extends only downward so it does not
				// cover the workspace name link above, and the negative margins keep
				// the row layout unchanged.
				className="size-6 -mx-1.25 -mb-2 pb-2 justify-center text-content-secondary hover:text-content-primary"
			>
				<UsersIcon className="size-icon-xs" />
			</TooltipTrigger>
			<TooltipContent className="flex w-56 flex-col p-0 pb-3">
				<div className="px-3 py-2">
					<h2
						id={headingId}
						className="m-0 text-sm font-semibold text-content-primary"
					>
						Workspace permissions
					</h2>
				</div>
				<ul
					aria-labelledby={headingId}
					// oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- keyboard users scroll the capped list from here.
					tabIndex={0}
					className={cn(
						"flex flex-col gap-1 mx-1 max-h-48 overflow-y-auto",
						"rounded-sm focus-visible:outline-solid focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-content-link",
					)}
				>
					{sortedActors.map((actor) => {
						const isAdmin = actor.roles.includes("admin");
						return (
							<li
								key={actor.id}
								className="flex items-center px-2 gap-2 text-sm text-content-secondary"
							>
								<span className="text-sm truncate">{actor.name}</span>
								{isAdmin && (
									<Badge size="sm" variant="default">
										Admin
									</Badge>
								)}
							</li>
						);
					})}
				</ul>
				{settingsPath && (
					<div className="px-3 pt-4">
						<Link
							href={settingsPath}
							className="text-sm text-content-link font-medium"
							onClick={(e) => e.stopPropagation()}
							showExternalIcon={false}
						>
							Change permissions
						</Link>
					</div>
				)}
			</TooltipContent>
		</Tooltip>
	);
};
