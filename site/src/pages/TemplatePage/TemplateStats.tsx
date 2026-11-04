import { Link } from "react-router";
import type {
	Foundation,
	Template,
	TemplateVersion,
} from "#/api/typesGenerated";
import { Stats, StatsItem } from "#/components/Stats/Stats";
import { linkToFoundation } from "#/modules/navigation";
import { createDayString } from "#/utils/createDayString";
import {
	formatTemplateActiveDevelopers,
	formatTemplateBuildTime,
} from "#/utils/templates";

type TemplateStatsProps = {
	template: Template;
	activeVersion: TemplateVersion;
	/** The foundation the template is attached to, when the user can read it. */
	foundation?: Foundation;
};

export const TemplateStats: React.FC<TemplateStatsProps> = ({
	template,
	activeVersion,
	foundation,
}) => {
	return (
		<Stats>
			<StatsItem
				label="Used by"
				value={
					<>
						{formatTemplateActiveDevelopers(template.active_user_count)}{" "}
						{template.active_user_count === 1 ? "developer" : "developers"}
					</>
				}
			/>
			<StatsItem
				label="Build time"
				value={formatTemplateBuildTime(template.build_time_stats.start.P50)}
			/>
			<StatsItem
				label="Active version"
				value={
					<Link to={`versions/${activeVersion.name}`}>
						{activeVersion.name}
					</Link>
				}
			/>
			<StatsItem
				label="Last updated"
				value={createDayString(template.updated_at)}
			/>
			<StatsItem label="Created by" value={template.created_by_name} />
			{foundation && (
				<StatsItem
					label="Foundation"
					value={
						<Link
							to={linkToFoundation(template.organization_name, foundation.name)}
						>
							{foundation.display_name || foundation.name}
						</Link>
					}
				/>
			)}
		</Stats>
	);
};
