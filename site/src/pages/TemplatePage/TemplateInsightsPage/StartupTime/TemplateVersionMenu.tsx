import { GitCommitHorizontalIcon } from "lucide-react";
import { ChevronDownIcon } from "#/components/AnimatedIcons/ChevronDown";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuLabel,
	DropdownMenuRadioGroup,
	DropdownMenuRadioItem,
	DropdownMenuSeparator,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { formatAgo, formatDuration, type VersionRow } from "./startupTimeStats";

const ALL_VERSIONS = "all";

type TemplateVersionMenuProps = {
	rows: readonly VersionRow[];
	/** Versions in the current filter. Empty means every version. */
	selected: readonly string[];
	/** Label of the current time range, for example "Last 7 days". */
	rangeLabel: string;
	now: number;
	onChange: (version: string | undefined) => void;
};

/**
 * Picks the template version the panel shows. It writes the same version
 * filter as the filter box, so the two always agree.
 */
export const TemplateVersionMenu: React.FC<TemplateVersionMenuProps> = ({
	rows,
	selected,
	rangeLabel,
	now,
	onChange,
}) => {
	const total = rows.reduce((sum, row) => sum + row.count, 0);
	const value =
		selected.length === 0
			? ALL_VERSIONS
			: selected.length === 1
				? selected[0]
				: "";
	const label =
		selected.length === 0
			? "All versions"
			: selected.length === 1
				? `Version ${selected[0]}`
				: `${selected.length} versions`;

	return (
		<DropdownMenu>
			<DropdownMenuTrigger asChild>
				<Button variant="outline" className="min-w-40 shrink-0">
					<GitCommitHorizontalIcon />
					{label}
					<ChevronDownIcon />
				</Button>
			</DropdownMenuTrigger>
			<DropdownMenuContent
				align="start"
				className="w-[min(26rem,var(--radix-popper-available-width))]"
			>
				<DropdownMenuLabel className="flex flex-col gap-0.5">
					<span className="text-content-primary">Template version</span>
					<span className="font-normal">
						Typical startup and starts, {rangeLabel.toLowerCase()}
					</span>
				</DropdownMenuLabel>
				<DropdownMenuRadioGroup
					value={value}
					onValueChange={(next) =>
						onChange(next === ALL_VERSIONS ? undefined : next)
					}
				>
					<DropdownMenuRadioItem value={ALL_VERSIONS} className="gap-3">
						<span className="flex-1">All versions</span>
						<span className="font-mono text-xs font-normal tabular-nums text-content-secondary">
							{total.toLocaleString("en-US")} starts
						</span>
					</DropdownMenuRadioItem>
					<DropdownMenuSeparator />
					{rows.map((row) => (
						<DropdownMenuRadioItem
							key={row.version.name}
							value={row.version.name}
							className="items-start gap-3"
						>
							<span className="flex min-w-0 flex-1 flex-col gap-0.5">
								<span className="flex flex-wrap items-center gap-x-2">
									{row.version.name}
									{row.latest && (
										<Badge size="sm" variant="green">
											Latest
										</Badge>
									)}
									<span className="text-xs font-normal text-content-secondary">
										pushed {formatAgo(row.version.pushedAt, now)}
									</span>
								</span>
								<span className="text-xs font-normal text-content-secondary">
									{row.version.change}
								</span>
							</span>
							<span className="flex shrink-0 flex-col items-end gap-0.5 font-mono text-xs font-normal tabular-nums">
								{row.count > 0 ? (
									<>
										<span className="text-content-primary">
											{row.typicalMs === undefined
												? "No ready starts"
												: `${formatDuration(row.typicalMs)} typical`}
										</span>
										<span className="text-content-secondary">
											{row.count.toLocaleString("en-US")}{" "}
											{row.count === 1 ? "start" : "starts"}
										</span>
									</>
								) : (
									<span className="text-content-secondary">No starts</span>
								)}
							</span>
						</DropdownMenuRadioItem>
					))}
				</DropdownMenuRadioGroup>
			</DropdownMenuContent>
		</DropdownMenu>
	);
};
