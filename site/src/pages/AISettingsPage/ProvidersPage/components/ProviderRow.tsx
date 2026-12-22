import { cn } from "cn";
import { ChevronRightIcon } from "lucide-react";
import { useNavigate } from "react-router";
import {
	AgentsUnsupportedProviderTypes,
	type AIProvider,
} from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { Badge } from "#/components/Badge/Badge";
import { TableCell, TableRow, TableRowLink } from "#/components/Table/Table";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useClickableTableRow } from "#/hooks/useClickableTableRow";
import { ProviderIcon } from "#/modules/aiModels/ProviderIcon";
import { getProviderDisplayType } from "./providerFormApiMap";

type ProviderRowProps = {
	provider: AIProvider;
	link: string;
};

export const ProviderRow: React.FC<ProviderRowProps> = ({ provider, link }) => {
	const navigate = useNavigate();
	const clickableProps = useClickableTableRow({
		onClick: () => navigate(link),
	});
	const displayName = provider.display_name || provider.name;
	const disabled = !provider.enabled;

	// Keep tooltip clicks from triggering the clickable row's navigation. Radix
	// composes its own click handler, so the tooltip still opens.
	const stopPropagation = (event: React.SyntheticEvent) => {
		event.stopPropagation();
	};

	return (
		<TableRow key={provider.name} {...clickableProps}>
			<TableCell className="min-w-0 px-4 py-3">
				<AvatarData
					title={
						<span className="flex items-center gap-2">
							<span
								className={cn("min-w-0", disabled && "text-content-secondary")}
							>
								<TableRowLink to={link} className="block max-w-full truncate">
									{displayName}
								</TableRowLink>
							</span>
							{disabled && (
								<Badge asChild size="sm" variant="default">
									<span>Disabled</span>
								</Badge>
							)}
						</span>
					}
					avatar={
						<Avatar
							size="lg"
							className={cn(
								"flex shrink-0 items-center justify-center",
								disabled && "opacity-50 grayscale",
							)}
						>
							<ProviderIcon
								provider={getProviderDisplayType(provider)}
								icon={provider.icon}
							/>
						</Avatar>
					}
				/>
			</TableCell>
			<TableCell className="min-w-0">
				<span
					className={cn(
						"block truncate",
						disabled ? "text-content-disabled" : "text-content-secondary",
					)}
					title={provider.base_url}
				>
					{provider.base_url}
				</span>
			</TableCell>
			<TableCell>
				<div className="flex flex-wrap items-center gap-1">
					{AgentsUnsupportedProviderTypes.some((t) => t === provider.type) && (
						<Tooltip>
							<TooltipTrigger asChild>
								<Badge
									asChild
									size="sm"
									variant="info"
									onClick={stopPropagation}
								>
									{/* sentence-case-expect: Agents is the product name. */}
									<button type="button">Not supported in Agents</button>
								</Badge>
							</TooltipTrigger>
							<TooltipContent className="max-w-xs">
								This provider works with the AI Gateway Proxy but Coder Agents
								can't use it.
							</TooltipContent>
						</Tooltip>
					)}
					{provider.status?.warnings && provider.status.warnings.length > 0 && (
						<Tooltip>
							<TooltipTrigger asChild>
								<Badge
									asChild
									size="sm"
									variant="warning"
									onClick={stopPropagation}
								>
									<button
										type="button"
										aria-label={`Warning: ${provider.status.warnings.join("; ")}`}
									>
										Warning
									</button>
								</Badge>
							</TooltipTrigger>
							<TooltipContent className="max-w-xs">
								{provider.status.warnings.map((warning) => (
									<p key={warning} className="wrap-break-word">
										{warning}
									</p>
								))}
							</TooltipContent>
						</Tooltip>
					)}
				</div>
			</TableCell>
			<TableCell className="w-10 text-center">
				<div className="flex justify-end items-center gap-8 pr-4">
					<ChevronRightIcon
						aria-hidden
						className="size-icon-sm text-content-secondary shrink-0"
					/>
				</div>
			</TableCell>
		</TableRow>
	);
};
