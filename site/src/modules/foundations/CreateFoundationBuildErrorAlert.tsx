import { getErrorDetail, getErrorMessage, getErrorStatus } from "#/api/errors";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";

const getCreateFoundationBuildErrorExplanation = (
	error: unknown,
): { title: string; description: string } | undefined => {
	switch (getErrorStatus(error)) {
		case 409:
			return {
				title: "The foundation changed since you reviewed it",
				description:
					"Another Apply or Destroy may be running, the reviewed Plan may be stale, templates may have been attached or detached, or destroy protection may block the build. Review the impact again before you retry.",
			};
		case 400:
			return {
				title: "The build request is invalid",
				description: "Check the version and Plan, then try again.",
			};
		default:
			return undefined;
	}
};

type CreateFoundationBuildErrorAlertProps = {
	error: unknown;
};

/** Shows why creating a foundation build failed, with the server's reason. */
export const CreateFoundationBuildErrorAlert: React.FC<
	CreateFoundationBuildErrorAlertProps
> = ({ error }) => {
	const explanation = getCreateFoundationBuildErrorExplanation(error);
	if (!explanation) {
		return <ErrorAlert error={error} />;
	}
	const message = getErrorMessage(error, explanation.title);
	const detail = getErrorDetail(error);

	return (
		<Alert severity="error" prominent>
			<AlertTitle>{explanation.title}</AlertTitle>
			<AlertDescription>
				<p className="m-0">
					{message}
					{detail && detail !== message && ` ${detail}`}
				</p>
				<p className="m-0 mt-2">{explanation.description}</p>
			</AlertDescription>
		</Alert>
	);
};
