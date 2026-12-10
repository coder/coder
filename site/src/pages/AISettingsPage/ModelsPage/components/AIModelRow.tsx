import { cn } from "cn";
import { ChevronRightIcon } from "lucide-react";
import type { AIModel, Organization } from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { Badge } from "#/components/Badge/Badge";
import { TableCell, TableRow } from "#/components/Table/Table";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useClickableTableRow } from "#/hooks/useClickableTableRow";
import { ProviderIcon } from "#/modules/aiModels/ProviderIcon";

type AIModelRowProps = {
	model: AIModel;
	/** Renders the Organization column when set. */
	organization?: Organization;
	/** Opens the model's page. The row isn't clickable when unset. */
	onClick?: () => void;
};

export const AIModelRow: React.FC<AIModelRowProps> = ({
	model,
	organization,
	onClick,
}) => {
	const clickableProps = useClickableTableRow({
		onClick: onClick ?? (() => {}),
	});
	const displayName = model.display_name || model.model;
	const organizationName = organization
		? organization.display_name || organization.name
		: "";
	const providerType = model.provider.type;
	// A model whose provider has been deleted cannot be used.
	const providerNotice = model.provider.deleted
		? "The provider connected to this model has been deleted."
		: null;
	const providerLabel = model.provider.display_name || model.provider.name;
	// TODO: confirm with Susana that an organization price means AI Gateway is configured.
	// Removing an organization price records a row with every price null, so
	// org_price_id stays set. Check the prices themselves instead.
	const hasGatewayConfig = Object.values(model.org_price).some(
		(price) => price !== null,
	);

	// Keep tooltip clicks from triggering the clickable row's navigation.
	const stopPropagation = (event: React.SyntheticEvent) => {
		event.stopPropagation();
	};

	return (
		<TableRow {...(onClick ? clickableProps : {})}>
			<TableCell className="min-w-0 px-4 py-3">
				<div className="flex min-w-0 items-center gap-4">
					<Avatar
						size="lg"
						className={cn(
							"flex shrink-0 items-center justify-center",
							model.state !== "active" && "opacity-50",
						)}
					>
						<Tooltip>
							<TooltipTrigger asChild>
								<span
									role="img"
									aria-label={`Provider type: ${providerType}`}
									className="flex items-center justify-center"
								>
									<ProviderIcon provider={providerType} />
								</span>
							</TooltipTrigger>
							<TooltipContent side="bottom">
								Provider type: <code className="font-mono">{providerType}</code>
							</TooltipContent>
						</Tooltip>
					</Avatar>
					<div className="flex min-w-0 items-center gap-2">
						<span
							className={cn(
								"truncate text-sm font-medium leading-6",
								model.state === "active"
									? "text-content-primary"
									: "text-content-secondary",
							)}
							title={displayName}
						>
							{displayName}
						</span>
						{model.state === "retired" && (
							<Badge variant="default" className="shrink-0">
								Retired
							</Badge>
						)}
						{providerNotice && (
							<Tooltip>
								<TooltipTrigger asChild>
									<Badge
										asChild
										variant="warning"
										className="shrink-0"
										onClick={stopPropagation}
									>
										<button type="button">Unavailable</button>
									</Badge>
								</TooltipTrigger>
								<TooltipContent side="bottom" className="max-w-60">
									{providerNotice}
								</TooltipContent>
							</Tooltip>
						)}
					</div>
				</div>
			</TableCell>
			{organization && (
				<TableCell className="min-w-0">
					<AvatarData
						truncate
						title={<span title={organizationName}>{organizationName}</span>}
						avatar={
							<Avatar
								variant="icon"
								src={organization.icon}
								fallback={organizationName}
							/>
						}
					/>
				</TableCell>
			)}
			<TableCell className="min-w-0">
				{!model.provider.deleted ? (
					<span
						className={cn(
							"block truncate text-sm font-medium leading-6",
							model.state === "active"
								? "text-content-secondary"
								: "text-content-disabled",
						)}
						title={providerLabel}
					>
						{providerLabel}
					</span>
				) : (
					<span className="truncate text-sm leading-6 text-content-secondary">
						Unset
					</span>
				)}
			</TableCell>
			<TableCell className="min-w-0">
				{hasGatewayConfig ? (
					<span
						className={cn(
							"block truncate text-sm font-medium leading-6",
							model.state === "active"
								? "text-content-secondary"
								: "text-content-disabled",
						)}
					>
						Configured
					</span>
				) : (
					<span className="truncate text-sm leading-6 text-content-secondary">
						Not configured
					</span>
				)}
			</TableCell>
			<TableCell className="min-w-0">
				<span
					className={cn(
						"block text-sm font-medium leading-6 tabular-nums",
						model.state === "active"
							? "text-content-secondary"
							: "text-content-disabled",
					)}
				>
					{model.coder_agents_configurations.length}
				</span>
			</TableCell>
			{onClick && (
				<TableCell className="w-10 text-center">
					<div className="flex justify-end items-center gap-8 pr-4">
						<ChevronRightIcon
							aria-hidden
							className="size-icon-sm text-content-secondary shrink-0"
						/>
					</div>
				</TableCell>
			)}
		</TableRow>
	);
};
