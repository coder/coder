import type { TemplateVersionWriter } from "#/api/typesGenerated";
import { Badge } from "#/components/Badge/Badge";

const writerLabels: Record<TemplateVersionWriter, string> = {
	coder_agents: "Written with Coder Agents",
};

type WrittenWithBadgeProps = {
	/** Empty or missing for a version a person wrote. */
	writer: TemplateVersionWriter | undefined;
};

/** Says that a template version was not written by hand. Renders nothing otherwise. */
export const WrittenWithBadge: React.FC<WrittenWithBadgeProps> = ({
	writer,
}) => {
	if (!writer) {
		return null;
	}
	// A newer server can name a writer this page does not know yet.
	return <Badge variant="info">{writerLabels[writer] ?? writer}</Badge>;
};
