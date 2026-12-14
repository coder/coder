import { ChevronRightIcon } from "lucide-react";
import type { ChatModel, Organization } from "#/api/typesGenerated";
import { Badge } from "#/components/Badge/Badge";
import { TableCell, TableRow } from "#/components/Table/Table";
import { useClickableTableRow } from "#/hooks/useClickableTableRow";
import {
	ModelCellPlaceholder,
	ModelCellText,
	ModelNameCell,
	OrganizationCell,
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
	const providerNotice = !hasProvider
		? "The provider connected to this model has been deleted."
		: !providerEnabled
			? "The provider connected to this model is disabled."
			: null;

	return (
		<TableRow {...clickableProps}>
			<ModelNameCell
				displayName={model.display_name || model.model}
				providerType={providerTypeByID.get(model.ai_provider_id) ?? ""}
				providerIcon={providerIcon}
				muted={!model.enabled}
				badges={
					<>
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
					</>
				}
				unavailableReason={providerNotice}
			/>
			{organization && <OrganizationCell organization={organization} />}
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
