import { ChevronRightIcon } from "lucide-react";
import type {
	AIModel,
	AIModelProvider,
	Organization,
} from "#/api/typesGenerated";
import { Badge } from "#/components/Badge/Badge";
import { TableCell, TableRow } from "#/components/Table/Table";
import { useClickableTableRow } from "#/hooks/useClickableTableRow";
import {
	ModelCellPlaceholder,
	ModelCellText,
	ModelNameCell,
	OrganizationCell,
} from "./ModelRowCells";

type AIModelRowProps = {
	model: AIModel;
	/** Renders the Organization column when set. */
	organization?: Organization;
	onClick: () => void;
};

/**
 * Why a model can't be used, shown in the Unavailable badge's tooltip, or
 * null when its provider is live. Matches the member view's ModelRow.
 */
const unavailableReason = (provider: AIModelProvider): string | null => {
	if (provider.deleted) {
		return "The provider connected to this model has been deleted.";
	}
	if (!provider.enabled) {
		return "The provider connected to this model is disabled.";
	}
	return null;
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
	// The AI Gateway column reads an organization price as AI Gateway being
	// configured. Removing an organization price records a row with every
	// price null, so org_price_id stays set: check the prices instead.
	const hasOrganizationPrice = Object.values(model.org_price).some(
		(price) => price !== null,
	);

	return (
		<TableRow {...clickableProps}>
			<ModelNameCell
				displayName={model.display_name || model.model}
				providerType={model.provider.type}
				muted={disabled}
				badges={
					<>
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
					</>
				}
				unavailableReason={unavailableReason(model.provider)}
			/>
			{organization && <OrganizationCell organization={organization} />}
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
