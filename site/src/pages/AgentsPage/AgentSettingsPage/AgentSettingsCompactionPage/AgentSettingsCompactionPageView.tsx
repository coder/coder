import { SectionHeader } from "../../components/SectionHeader";
import { UserCompactionThresholdSettings } from "../../components/UserCompactionThresholdSettings";

type AgentSettingsCompactionPageViewProps = React.ComponentProps<
	typeof UserCompactionThresholdSettings
>;

/** Users edit personal thresholds, but estimates include organization overrides. */
export const AgentSettingsCompactionPageView: React.FC<
	AgentSettingsCompactionPageViewProps
> = (props) => (
	<div className="flex flex-col gap-8">
		<SectionHeader
			label="Compaction"
			description="Choose when to summarize a conversation as a percentage of the model's context window. Set it to 100% to turn off the model's threshold. Organization overrides still apply."
		/>
		<UserCompactionThresholdSettings {...props} />
	</div>
);
