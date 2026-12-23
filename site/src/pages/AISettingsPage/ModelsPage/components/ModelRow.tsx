import { useNavigate } from "react-router";
import type { ChatModel, Organization } from "#/api/typesGenerated";
import { TableCell, TableRow } from "#/components/Table/Table";
import { useClickableTableRow } from "#/hooks/useClickableTableRow";
import {
	ModelCellPlaceholder,
	ModelCellText,
	ModelNameCell,
	ModelRowChevronCell,
	OrganizationCell,
	providerUnavailableReason,
} from "./ModelRowCells";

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
	link: string;
};

export const ModelRow: React.FC<ModelRowProps> = ({
	model,
	organization,
	providerLabel,
	providerTypeByID,
	providerIcon,
	hasProvider,
	providerEnabled,
	link,
}) => {
	const navigate = useNavigate();
	const clickableProps = useClickableTableRow({
		onClick: () => navigate(link),
	});
	// Models whose provider is missing or disabled cannot be used, so the
	// status cell surfaces that regardless of the persisted enabled flag.
	const providerNotice = providerUnavailableReason(
		!hasProvider,
		providerEnabled,
	);

	return (
		<TableRow {...clickableProps}>
			<ModelNameCell
				displayName={model.display_name || model.model}
				providerType={providerTypeByID.get(model.ai_provider_id) ?? ""}
				providerIcon={providerIcon}
				isDefault={model.is_default}
				disabled={!model.enabled}
				unavailableReason={providerNotice}
				link={link}
			/>
			<OrganizationCell organization={organization} />
			<TableCell>
				{hasProvider ? (
					<ModelCellText muted={!model.enabled} title={providerLabel}>
						{providerLabel}
					</ModelCellText>
				) : (
					<ModelCellPlaceholder>Unset</ModelCellPlaceholder>
				)}
			</TableCell>
			<ModelRowChevronCell />
		</TableRow>
	);
};
