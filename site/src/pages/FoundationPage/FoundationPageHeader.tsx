import type { Foundation } from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import { Margins } from "#/components/Margins/Margins";
import {
	PageHeader,
	PageHeaderSubtitle,
	PageHeaderTitle,
} from "#/components/PageHeader/PageHeader";
import { FoundationStatusBadge } from "#/modules/foundations/FoundationStatusBadge";

type FoundationPageHeaderProps = {
	foundation: Foundation;
	actions?: React.ReactNode;
};

/** Identifies the foundation above its tabs, with its current status. */
export const FoundationPageHeader: React.FC<FoundationPageHeaderProps> = ({
	foundation,
	actions,
}) => {
	const title = foundation.display_name || foundation.name;

	return (
		<Margins>
			<PageHeader actions={actions}>
				<div className="flex flex-row gap-4">
					<Avatar
						size="lg"
						variant="icon"
						src={foundation.icon}
						fallback={title}
					/>
					<div className="flex flex-col gap-1">
						<div className="flex flex-row items-center gap-2">
							<PageHeaderTitle>{title}</PageHeaderTitle>
							<FoundationStatusBadge status={foundation.status} size="md" />
						</div>
						<PageHeaderSubtitle className="font-mono">
							{foundation.name}
						</PageHeaderSubtitle>
						{foundation.description && (
							<p className="m-0 text-sm text-content-secondary">
								{foundation.description}
							</p>
						)}
					</div>
				</div>
			</PageHeader>
		</Margins>
	);
};
