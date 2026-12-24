import { useDashboard } from "#/modules/dashboard/useDashboard";
import { TemplatePageHeader } from "./TemplatePageHeader";

type TemplateHeaderProps = Omit<
	React.ComponentProps<typeof TemplatePageHeader>,
	"canEditWithAI"
>;

/** The template page header, with the entry points this user is offered. */
export const TemplateHeader: React.FC<TemplateHeaderProps> = (props) => {
	const { experiments } = useDashboard();
	const canEditWithAI =
		experiments.includes("ai-template-writing") &&
		props.permissions.canUpdateTemplate;

	return <TemplatePageHeader {...props} canEditWithAI={canEditWithAI} />;
};
