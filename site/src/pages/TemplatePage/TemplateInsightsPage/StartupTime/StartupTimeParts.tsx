import { cn } from "cn";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { OWNER_ORDER, OWNERS, type StageOwner } from "./startupTimeModel";
import { formatDuration, formatShare } from "./startupTimeStats";

/** Small uppercase label with a brand square, from the 2027 visual direction. */
export const Eyebrow: React.FC<{
	children: React.ReactNode;
	className?: string;
}> = ({ children, className }) => (
	<div
		className={cn(
			"flex items-center gap-2 font-mono text-2xs font-medium uppercase tracking-[0.14em] text-highlight-purple",
			className,
		)}
	>
		<span aria-hidden className="size-1.5 shrink-0 bg-highlight-purple" />
		{children}
	</div>
);

/** Calm surface for one block of the dashboard. */
export const GlanceCard: React.FC<{
	children: React.ReactNode;
	className?: string;
	id?: string;
}> = ({ children, className, id }) => (
	<div
		id={id}
		className={cn(
			"rounded-lg border border-solid border-border bg-surface-secondary p-5",
			className,
		)}
	>
		{children}
	</div>
);

export const Chip: React.FC<{
	children: React.ReactNode;
	tone?: "error";
	className?: string;
}> = ({ children, tone, className }) => (
	<span
		className={cn(
			"inline-flex h-5 items-center whitespace-nowrap rounded border border-solid px-1.5 font-mono text-2xs",
			tone === "error"
				? "border-border-destructive/40 bg-surface-red text-content-destructive"
				: "border-border bg-surface-tertiary text-content-secondary",
			className,
		)}
	>
		{children}
	</span>
);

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
	<span className="inline-flex items-center gap-1.5 whitespace-nowrap text-xs text-content-secondary">
		<OwnerDot owner={owner} />
		{OWNERS[owner].shortLabel}
	</span>
);

export const SectionHeading: React.FC<{
	title: string;
	eyebrow?: string;
	description?: React.ReactNode;
	actions?: React.ReactNode;
}> = ({ title, eyebrow, description, actions }) => (
	<div className="mb-4 flex flex-wrap items-end justify-between gap-3">
		<div className="flex flex-col gap-2">
			{eyebrow && <Eyebrow>{eyebrow}</Eyebrow>}
			<div>
				<h3 className="m-0 text-base font-medium text-content-primary">
					{title}
				</h3>
				{description && (
					<p className="m-0 mt-1 max-w-3xl text-xs text-content-secondary">
						{description}
					</p>
				)}
			</div>
		</div>
		{actions}
	</div>
);

export const ShareBar: React.FC<{ share: number; owner: StageOwner }> = ({
	share,
	owner,
}) => (
	<div className="flex items-center gap-2">
		<div className="relative h-1.5 w-24 shrink-0 rounded-full bg-surface-tertiary">
			<div
				className={cn(
					"absolute inset-y-0 left-0 rounded-full",
					OWNERS[owner].barClassName,
				)}
				style={{ width: `${Math.min(100, Math.max(0, share * 100))}%` }}
			/>
		</div>
		<span className="w-9 text-right font-mono text-xs tabular-nums">
			{formatShare(share)}
		</span>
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
				"flex w-full gap-0.5 overflow-hidden rounded-sm",
				size === "lg" ? "h-2.5" : "h-1.5",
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
