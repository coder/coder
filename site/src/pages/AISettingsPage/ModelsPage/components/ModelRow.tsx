import { cn } from "cn";
import { ChevronRightIcon } from "lucide-react";
import type { ChatModel, Organization } from "#/api/typesGenerated";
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

type ModelRowProps = {
	model: ChatModel;
	/** Renders the Organization column when set. */
	organization?: Organization;
	providerLabel: string;
	providerTypeByID: ReadonlyMap<string, string>;
	/** Icon configured on the model's provider, if any. */
	providerIcon?: string;
	hasProvider: boolean;
	providerEnabled: boolean;
	onClick: () => void;
};

export const ModelRow: React.FC<ModelRowProps> = ({
	model,
	organization,
	providerLabel,
	providerTypeByID,
	providerIcon,
	hasProvider,
	providerEnabled,
	onClick,
}) => {
	const clickableProps = useClickableTableRow({ onClick });
	const displayName = model.display_name || model.model;
	const organizationName = organization
		? organization.display_name || organization.name
		: "";
	const providerType = providerTypeByID.get(model.ai_provider_id) ?? "";
	// Models whose provider is missing or disabled cannot be used, so the
	// status cell surfaces that regardless of the persisted enabled flag.
	const providerNotice = !hasProvider
		? "The provider connected to this model has been deleted."
		: !providerEnabled
			? "The provider connected to this model is disabled."
			: null;

	// Keep tooltip clicks from triggering the clickable row's navigation.
	const stopPropagation = (event: React.SyntheticEvent) => {
		event.stopPropagation();
	};

	return (
		<TableRow {...clickableProps}>
			<TableCell className="min-w-0 px-4 py-3">
				<div className="flex min-w-0 items-center gap-4">
					<Avatar
						size="lg"
						className={cn(
							"flex shrink-0 items-center justify-center",
							!model.enabled && "opacity-50",
						)}
					>
						{providerType ? (
							<Tooltip>
								<TooltipTrigger asChild>
									<span
										role="img"
										aria-label={`Provider type: ${providerType}`}
										className="flex items-center justify-center"
									>
										<ProviderIcon provider={providerType} icon={providerIcon} />
									</span>
								</TooltipTrigger>
								<TooltipContent side="bottom">
									Provider type:{" "}
									<code className="font-mono">{providerType}</code>
								</TooltipContent>
							</Tooltip>
						) : (
							<ProviderIcon provider={providerType} icon={providerIcon} />
						)}
					</Avatar>
					<div className="flex min-w-0 items-center gap-2">
						<span
							className={cn(
								"truncate text-sm font-medium leading-6",
								model.enabled
									? "text-content-primary"
									: "text-content-secondary",
							)}
							title={displayName}
						>
							{displayName}
						</span>
						{model.is_default && (
							<Badge variant="default" className="shrink-0">
								Default
							</Badge>
						)}
						{!model.enabled && (
							<Badge variant="default" className="shrink-0">
								Disabled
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
				{hasProvider ? (
					<span
						className={cn(
							"block truncate text-sm font-medium leading-6",
							model.enabled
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
