import { getErrorMessageWithDetail, getErrorStatus } from "#/api/errors";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";

export type ErrorExplanation = {
	title: string;
	/** What the user can do about the error. */
	description?: string;
};

type ExplainedErrorAlertProps = {
	error: unknown;
	/**
	 * Explains the error by its HTTP status. Errors it returns undefined for
	 * show as a generic error alert.
	 */
	explain: (status: number | undefined) => ErrorExplanation | undefined;
};

/** Shows why a request failed, explained by status, with the server's reason. */
export const ExplainedErrorAlert: React.FC<ExplainedErrorAlertProps> = ({
	error,
	explain,
}) => {
	const explanation = explain(getErrorStatus(error));
	if (!explanation) {
		return <ErrorAlert error={error} />;
	}

	return (
		<Alert severity="error" prominent>
			<AlertTitle>{explanation.title}</AlertTitle>
			<AlertDescription>
				<p className="m-0">
					{getErrorMessageWithDetail(error, explanation.title)}
				</p>
				{explanation.description && (
					<p className="m-0 mt-2">{explanation.description}</p>
				)}
			</AlertDescription>
		</Alert>
	);
};
