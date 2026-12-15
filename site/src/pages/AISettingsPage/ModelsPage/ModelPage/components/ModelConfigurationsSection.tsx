import type { ChatModel } from "#/api/typesGenerated";
import { Badge } from "#/components/Badge/Badge";
import { SettingsSection } from "#/pages/AISettingsPage/components/SettingsSection";

type ModelConfigurationsSectionProps = {
	configurations: readonly ChatModel[];
};

/** Lists every configuration that uses the model, disabled ones included. */
export const ModelConfigurationsSection: React.FC<
	ModelConfigurationsSectionProps
> = ({ configurations }) => (
	<SettingsSection
		title="Coder Agents configurations"
		description="Coder Agents configurations that use this model."
	>
		{configurations.length === 0 ? (
			<p className="m-0 text-sm text-content-secondary">
				No Coder Agents configurations use this model.
			</p>
		) : (
			<ul className="m-0 flex list-none flex-col gap-2 p-0">
				{configurations.map((configuration) => (
					<li
						key={configuration.id}
						className="flex items-center justify-between gap-4 rounded-md border border-solid px-4 py-3"
					>
						<div className="flex min-w-0 items-center gap-2">
							<span className="truncate text-sm font-medium">
								{configuration.display_name || configuration.model}
							</span>
							{configuration.is_default && (
								<Badge variant="default" className="shrink-0">
									Default
								</Badge>
							)}
							{!configuration.enabled && (
								<Badge variant="default" className="shrink-0">
									Disabled
								</Badge>
							)}
						</div>
						<span className="shrink-0 text-sm text-content-secondary">
							{configuration.context_limit.toLocaleString("en-US")} token
							context
						</span>
					</li>
				))}
			</ul>
		)}
	</SettingsSection>
);
