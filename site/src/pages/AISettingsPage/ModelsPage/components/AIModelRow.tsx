import type {
	AIModel,
	AIModelProvider,
	Organization,
} from "#/api/typesGenerated";
import { Badge } from "#/components/Badge/Badge";
import { TableCell, TableRow } from "#/components/Table/Table";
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

/** A row of the admin models table, showing one AI Governance model. */
export const AIModelRow: React.FC<AIModelRowProps> = ({
	model,
	organization,
}) => {
	const muted = model.state !== "active";
	const providerLabel = model.provider.display_name || model.provider.name;
	// The AI Gateway column reads an organization price as AI Gateway being
	// configured. Removing an organization price records a row with every
	// price null, so org_price_id stays set: check the prices instead.
	const hasOrganizationPrice = Object.values(model.org_price).some(
		(price) => price !== null,
	);

	return (
		<TableRow>
			<ModelNameCell
				displayName={model.display_name || model.model}
				providerType={model.provider.type}
				muted={muted}
				badges={
					model.state === "retired" && (
						<Badge variant="default" className="shrink-0">
							Retired
						</Badge>
					)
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
					<ModelCellText muted={muted} title={providerLabel}>
						{providerLabel}
					</ModelCellText>
				)}
			</TableCell>
			<TableCell>
				{hasOrganizationPrice ? (
					<ModelCellText muted={muted}>Configured</ModelCellText>
				) : (
					<ModelCellPlaceholder>Not configured</ModelCellPlaceholder>
				)}
			</TableCell>
			<TableCell>
				<ModelCellText muted={muted} className="tabular-nums">
					{model.coder_agents_configurations.length}
				</ModelCellText>
			</TableCell>
		</TableRow>
	);
};
