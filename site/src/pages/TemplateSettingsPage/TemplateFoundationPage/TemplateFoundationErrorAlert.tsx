import {
	type ErrorExplanation,
	ExplainedErrorAlert,
} from "#/modules/foundations/ExplainedErrorAlert";

/**
 * Explains why attaching, switching, or detaching a template's foundation
 * failed, by the status the server responded with.
 */
export const explainTemplateFoundationError = (
	status: number | undefined,
): ErrorExplanation | undefined => {
	switch (status) {
		case 403:
			return {
				title: "You don't have permission to change this template's foundation",
				description:
					"Attaching needs permission to update the template and to use the foundation. Switching and detaching also need permission to use the current foundation.",
			};
		case 409:
			return {
				title: "The foundation is being destroyed",
				description:
					"Wait for the Destroy to finish, or cancel it, then try again.",
			};
		case 404:
			return { title: "The template or foundation no longer exists" };
		case 400:
			return { title: "The foundation can't be attached" };
		default:
			return undefined;
	}
};

type TemplateFoundationErrorAlertProps = {
	error: unknown;
};

/**
 * Shows why attaching, switching, or detaching a template's foundation failed,
 * with the server's reason.
 */
export const TemplateFoundationErrorAlert: React.FC<
	TemplateFoundationErrorAlertProps
> = ({ error }) => {
	return (
		<ExplainedErrorAlert
			error={error}
			explain={explainTemplateFoundationError}
		/>
	);
};
