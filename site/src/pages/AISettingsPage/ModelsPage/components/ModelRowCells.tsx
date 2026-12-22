import { cn } from "cn";
import { ChevronRightIcon } from "lucide-react";
import type { Organization } from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { Badge } from "#/components/Badge/Badge";
import { TableCell, TableRowLink } from "#/components/Table/Table";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { ProviderIcon } from "#/modules/aiModels/ProviderIcon";

type ModelNameCellProps = {
	displayName: string;
	/** Provider type shown in the icon's tooltip. The tooltip is left out when empty. */
	providerType: string;
	/** Icon configured on the model's provider, if any. */
	providerIcon?: string;
	/** Shows the Default badge. */
	isDefault: boolean;
	/** Dims the icon and name and shows the Disabled badge. */
	disabled: boolean;
	/** Why the model can't be used. Shown in an Unavailable badge's tooltip when set. */
	unavailableReason: string | null;
	/** Path the name links to, for rows that open a page. */
	link?: string;
};

/**
 * Why a model can't be used because of its provider, shown in the Unavailable
 * badge's tooltip, or null when the provider is live.
 */
export const providerUnavailableReason = (
	deleted: boolean,
	enabled: boolean,
): string | null => {
	if (deleted) {
		return "The provider connected to this model has been deleted.";
	}
	if (!enabled) {
		return "The provider connected to this model is disabled.";
	}
	return null;
};

/** The Name cell of a models table row: provider icon, name, and badges. */
export const ModelNameCell: React.FC<ModelNameCellProps> = ({
	displayName,
	providerType,
	providerIcon,
	isDefault,
	disabled,
	unavailableReason,
	link,
}) => (
	<TableCell className="px-4 py-3">
		<div className="flex min-w-0 items-center gap-4">
			<Avatar
				size="lg"
				className={cn(
					"flex shrink-0 items-center justify-center",
					disabled && "opacity-50",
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
							Provider type: <code className="font-mono">{providerType}</code>
						</TooltipContent>
					</Tooltip>
				) : (
					<ProviderIcon provider={providerType} icon={providerIcon} />
				)}
			</Avatar>
			<div className="flex min-w-0 items-center gap-2">
				<span
					className={cn(
						"text-sm font-medium leading-6",
						link ? "min-w-0" : "truncate",
						disabled ? "text-content-secondary" : "text-content-primary",
					)}
					title={displayName}
				>
					{link ? (
						<TableRowLink to={link} className="block max-w-full truncate">
							{displayName}
						</TableRowLink>
					) : (
						displayName
					)}
				</span>
				{isDefault && (
					<Badge variant="default" className="shrink-0">
						Default
					</Badge>
				)}
				{disabled && (
					<Badge variant="default" className="shrink-0">
						Disabled
					</Badge>
				)}
				{unavailableReason && (
					<Tooltip>
						{/* Keep tooltip clicks from triggering a clickable row's navigation. */}
						<TooltipTrigger asChild>
							<Badge
								asChild
								variant="warning"
								className="shrink-0"
								onClick={(event) => event.stopPropagation()}
							>
								<button type="button">Unavailable</button>
							</Badge>
						</TooltipTrigger>
						<TooltipContent side="bottom" className="max-w-60">
							{unavailableReason}
						</TooltipContent>
					</Tooltip>
				)}
			</div>
		</div>
	</TableCell>
);

/** The Organization cell of a models table row. Nothing renders when the organization is undefined. */
export const OrganizationCell: React.FC<{
	organization: Organization | undefined;
}> = ({ organization }) => {
	if (!organization) {
		return null;
	}
	const organizationName = organization.display_name || organization.name;
	return (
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
	);
};

type ModelCellTextProps = {
	/** Dims the text of a disabled model. */
	muted: boolean;
	title?: string;
	className?: string;
	children: React.ReactNode;
};

/** A value in a models table cell. */
export const ModelCellText: React.FC<ModelCellTextProps> = ({
	muted,
	title,
	className,
	children,
}) => (
	<span
		className={cn(
			"block truncate text-sm font-medium leading-6",
			muted ? "text-content-disabled" : "text-content-secondary",
			className,
		)}
		title={title}
	>
		{children}
	</span>
);

/** Text shown in a models table cell that has no value, such as "Unset". */
export const ModelCellPlaceholder: React.FC<{
	title?: string;
	children: React.ReactNode;
}> = ({ title, children }) => (
	<span
		className="block truncate text-sm leading-6 text-content-secondary"
		title={title}
	>
		{children}
	</span>
);

/** The last cell of a clickable models table row, showing that it opens a page. */
export const ModelRowChevronCell: React.FC = () => (
	<TableCell className="w-10">
		<div className="flex justify-end items-center pr-4">
			<ChevronRightIcon
				aria-hidden
				className="size-icon-sm text-content-secondary shrink-0"
			/>
		</div>
	</TableCell>
);
