import { ChevronRightIcon } from "lucide-react";
import type { ChatModel, Organization } from "#/api/typesGenerated";
import { TableCell, TableRow } from "#/components/Table/Table";
import { useClickableTableRow } from "#/hooks/useClickableTableRow";
import {
	ModelCellPlaceholder,
	ModelCellText,
	ModelNameCell,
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
