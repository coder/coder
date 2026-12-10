import { ChevronRightIcon } from "lucide-react";
import type { AIModel, Organization } from "#/api/typesGenerated";
import { TableCell, TableRow } from "#/components/Table/Table";
import { useClickableTableRow } from "#/hooks/useClickableTableRow";
import { aiModelDisplayName } from "../modelsList";
import {
	ModelCellPlaceholder,
	ModelCellText,
	ModelNameCell,
	OrganizationCell,
	providerUnavailableReason,
} from "./ModelRowCells";

type AIModelRowProps = {
	model: AIModel;
	/** Renders the Organization column when set. */
	organization?: Organization;
	onClick: () => void;
};

/**
 * A row of the admin models table, showing one AI Governance model. The list
 * returns only active models, because retiring models is deferred.
 */
export const AIModelRow: React.FC<AIModelRowProps> = ({
	model,
	organization,
	onClick,
}) => {
	const clickableProps = useClickableTableRow({ onClick });
	const providerLabel = model.provider.display_name || model.provider.name;
	const configurations = model.coder_agents_configurations;
	// As in the member view: Default when one of the model's Coder Agents
	// configurations is the default, Disabled when it has configurations and
	// none of them is enabled.
	const isDefault = configurations.some((config) => config.is_default);
	const disabled =
		configurations.length > 0 &&
		configurations.every((config) => !config.enabled);
	// The AI Gateway column reads an organization price in effect as AI
	// Gateway being configured. price_source decides it: a removed price
	// keeps org_price_id set, and a deleted provider's price no longer applies.
	const hasOrganizationPrice = model.price_source === "organization";

	return (
		<TableRow {...clickableProps}>
			<ModelNameCell
				displayName={aiModelDisplayName(model)}
				providerType={model.provider.type}
				isDefault={isDefault}
				disabled={disabled}
				unavailableReason={providerUnavailableReason(
					model.provider.deleted,
					model.provider.enabled,
				)}
			/>
			<OrganizationCell organization={organization} />
			<TableCell>
				{model.provider.deleted ? (
					<ModelCellPlaceholder title={providerLabel}>
						{providerLabel} (deleted)
					</ModelCellPlaceholder>
				) : (
					<ModelCellText muted={disabled} title={providerLabel}>
						{providerLabel}
					</ModelCellText>
				)}
			</TableCell>
			<TableCell>
				{hasOrganizationPrice ? (
					<ModelCellText muted={disabled}>Configured</ModelCellText>
				) : (
					<ModelCellPlaceholder>Not configured</ModelCellPlaceholder>
				)}
			</TableCell>
			<TableCell>
				<ModelCellText muted={disabled} className="tabular-nums">
					{model.coder_agents_configurations.length}
				</ModelCellText>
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
