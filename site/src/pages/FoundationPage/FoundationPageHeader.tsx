import { EllipsisVerticalIcon } from "lucide-react";
import type { Foundation, FoundationPlanMode } from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { Margins } from "#/components/Margins/Margins";
import {
	PageHeader,
	PageHeaderSubtitle,
	PageHeaderTitle,
} from "#/components/PageHeader/PageHeader";
import { Spinner } from "#/components/Spinner/Spinner";
import { FoundationStatusBadge } from "#/modules/foundations/FoundationStatusBadge";

type FoundationPageHeaderProps = {
	foundation: Foundation;
	organizationName: string;
	/** Whether the header offers a Plan of the latest version. */
	canPlan: boolean;
	canPlanDestroy: boolean;
	isPlanning: boolean;
	onPlan: (planMode: FoundationPlanMode) => void;
};

/** The header above a foundation's tabs. */
export const FoundationPageHeader: React.FC<FoundationPageHeaderProps> = ({
	foundation,
	organizationName,
	canPlan,
	canPlanDestroy,
	isPlanning,
	onPlan,
}) => {
	const title = foundation.display_name || foundation.name;

	return (
		<Margins>
			<PageHeader
				actions={
					(canPlan || canPlanDestroy) && (
						<FoundationHeaderActions
							canPlan={canPlan}
							canPlanDestroy={canPlanDestroy}
							isPlanning={isPlanning}
							onPlan={onPlan}
						/>
					)
				}
			>
				<div className="flex gap-4">
					<Avatar
						size="lg"
						variant="icon"
						src={foundation.icon}
						fallback={title}
					/>
					<div className="flex flex-col gap-1">
						<div className="flex items-center gap-2">
							<PageHeaderTitle>{title}</PageHeaderTitle>
							<FoundationStatusBadge status={foundation.status} />
						</div>
						<PageHeaderSubtitle className="font-mono">
							{organizationName}/{foundation.name}
						</PageHeaderSubtitle>
						{foundation.description !== "" && (
							<PageHeaderSubtitle>{foundation.description}</PageHeaderSubtitle>
						)}
					</div>
				</div>
			</PageHeader>
		</Margins>
	);
};

type FoundationHeaderActionsProps = Pick<
	FoundationPageHeaderProps,
	"canPlan" | "canPlanDestroy" | "isPlanning" | "onPlan"
>;

/** The header's Plan button and its menu with "Plan a destroy". */
const FoundationHeaderActions: React.FC<FoundationHeaderActionsProps> = ({
	canPlan,
	canPlanDestroy,
	isPlanning,
	onPlan,
}) => {
	if (!canPlan && !canPlanDestroy) {
		return null;
	}

	return (
		<>
			{canPlan && (
				<Button
					variant="outline"
					disabled={isPlanning}
					onClick={() => onPlan("normal")}
				>
					<Spinner loading={isPlanning} />
					Plan
				</Button>
			)}
			{canPlanDestroy && (
				<DropdownMenu>
					<DropdownMenuTrigger asChild>
						<Button size="icon-lg" variant="outline" aria-label="Open menu">
							<EllipsisVerticalIcon aria-hidden="true" />
						</Button>
					</DropdownMenuTrigger>
					<DropdownMenuContent align="end">
						<DropdownMenuItem
							disabled={isPlanning}
							onSelect={() => onPlan("destroy")}
						>
							Plan a destroy
						</DropdownMenuItem>
					</DropdownMenuContent>
				</DropdownMenu>
			)}
		</>
	);
};
