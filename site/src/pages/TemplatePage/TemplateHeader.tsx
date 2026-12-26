import { useQuery } from "react-query";
import { templateWritingReadiness } from "#/api/queries/templateDrafts";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { TemplatePageHeader } from "./TemplatePageHeader";

type TemplateHeaderProps = Omit<
	React.ComponentProps<typeof TemplatePageHeader>,
	"canEditWithAI"
>;

/** The template page header, with the entry points this user is offered. */
export const TemplateHeader: React.FC<TemplateHeaderProps> = (props) => {
	const { experiments } = useDashboard();
	const canStartTemplateWriting =
		experiments.includes("ai-template-writing") &&
		props.permissions.canUpdateTemplate;
	// The entry point is left out only when template writing is turned off.
	// Every other reason, and a failed request, is explained on the page it
	// opens.
	const readinessQuery = useQuery({
		...templateWritingReadiness(props.template.id),
		enabled: canStartTemplateWriting,
	});

	return (
		<TemplatePageHeader
			{...props}
			canEditWithAI={
				canStartTemplateWriting && readinessQuery.data?.reason !== "disabled"
			}
		/>
	);
};
