import { cn } from "cn";
import { Badge } from "#/components/Badge/Badge";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { OWNER_ORDER, OWNERS, type StageOwner } from "./startupTimeModel";
import { formatDuration, formatShare } from "./startupTimeStats";

export const OwnerDot: React.FC<{ owner: StageOwner; className?: string }> = ({
	owner,
	className,
}) => (
	<span
		aria-hidden
		className={cn(
			"inline-block size-2 shrink-0 rounded-full",
			OWNERS[owner].barClassName,
			className,
		)}
	/>
);

export const OwnerBadge: React.FC<{ owner: StageOwner }> = ({ owner }) => (
	<Badge
		size="sm"
		variant={
			owner === "coder" ? "info" : owner === "customer" ? "purple" : "default"
		}
		className="whitespace-nowrap px-1.5"
	>
		{OWNERS[owner].shortLabel}
	</Badge>
);

export const SectionHeading: React.FC<{
	title: string;
	description?: React.ReactNode;
	actions?: React.ReactNode;
}> = ({ title, description, actions }) => (
	<div className="flex flex-wrap items-end justify-between gap-3 mb-3">
		<div>
			<h3 className="m-0 text-sm font-semibold text-content-primary">
				{title}
			</h3>
			{description && (
				<p className="m-0 mt-0.5 text-xs text-content-secondary">
					{description}
				</p>
			)}
		</div>
		{actions}
	</div>
);

export const ShareBar: React.FC<{ share: number; owner: StageOwner }> = ({
	share,
	owner,
}) => (
	<div className="flex items-center gap-2">
		<div className="relative h-1.5 w-24 shrink-0 rounded-full bg-surface-quaternary">
			<div
				className={cn(
					"absolute inset-y-0 left-0 rounded-full",
					OWNERS[owner].barClassName,
				)}
				style={{ width: `${Math.min(100, Math.max(0, share * 100))}%` }}
			/>
		</div>
		<span className="w-9 text-right tabular-nums">{formatShare(share)}</span>
	</div>
);

type OwnerSplitBarProps = {
	ownerMs: Record<StageOwner, number>;
	className?: string;
	size?: "lg" | "sm";
};

/** One bar split by who can make the time faster. */
export const OwnerSplitBar: React.FC<OwnerSplitBarProps> = ({
	ownerMs,
	className,
	size = "lg",
}) => {
	const total = OWNER_ORDER.reduce((sum, owner) => sum + ownerMs[owner], 0);
	if (total <= 0) {
		return null;
	}
	return (
		<div
			className={cn(
				"flex w-full gap-0.5 overflow-hidden rounded-md",
				size === "lg" ? "h-3" : "h-2",
				className,
			)}
		>
			{OWNER_ORDER.map((owner) => {
				const share = ownerMs[owner] / total;
				if (share <= 0) {
					return null;
				}
				return (
					<Tooltip key={owner}>
						<TooltipTrigger asChild>
							<div
								className={cn("h-full", OWNERS[owner].barClassName)}
								style={{ width: `${share * 100}%` }}
							/>
						</TooltipTrigger>
						<TooltipContent>
							{OWNERS[owner].label}: {formatDuration(ownerMs[owner])} (
							{formatShare(share)})
						</TooltipContent>
					</Tooltip>
				);
			})}
		</div>
	);
};
