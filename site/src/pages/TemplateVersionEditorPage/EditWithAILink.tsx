import { SparklesIcon } from "lucide-react";
import { Link as RouterLink } from "react-router";
import { TopbarButton } from "#/components/FullPageLayout/Topbar";
import { useDashboard } from "#/modules/dashboard/useDashboard";

type EditWithAILinkProps = {
	templateLink: string;
};

/** The way from the template editor into a template writing session. */
export const EditWithAILink: React.FC<EditWithAILinkProps> = ({
	templateLink,
}) => {
	const { experiments } = useDashboard();
	if (!experiments.includes("ai-template-writing")) {
		return null;
	}
	return (
		<TopbarButton asChild>
			<RouterLink to={`${templateLink}/ai-edit`}>
				<SparklesIcon />
				Edit with AI
			</RouterLink>
		</TopbarButton>
	);
};
