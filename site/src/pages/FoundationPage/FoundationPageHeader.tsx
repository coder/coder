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
	organizationName: string;
};

/** The header above a foundation's tabs. */
export const FoundationPageHeader: React.FC<FoundationPageHeaderProps> = ({
	foundation,
	organizationName,
}) => {
	const title = foundation.display_name || foundation.name;

	return (
		<Margins>
			<PageHeader>
				<div className="flex gap-4">
					<Avatar
						size="lg"
						variant="icon"
						src={foundation.icon}
						fallback={title}
					/>
					<div className="flex flex-col gap-1">
						<div className="flex items-center gap-2">
							<PageHeaderTitle>{title}</PageHeaderTitle>
							<FoundationStatusBadge status={foundation.status} />
						</div>
						<PageHeaderSubtitle className="font-mono">
							{organizationName}/{foundation.name}
						</PageHeaderSubtitle>
						{foundation.description !== "" && (
							<PageHeaderSubtitle>{foundation.description}</PageHeaderSubtitle>
						)}
					</div>
				</div>
			</PageHeader>
		</Margins>
	);
};
