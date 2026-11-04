import {
	type ErrorExplanation,
	ExplainedErrorAlert,
} from "./ExplainedErrorAlert";

const explainCreateFoundationBuildError = (
	status: number | undefined,
): ErrorExplanation | undefined => {
	switch (status) {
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
	return (
		<ExplainedErrorAlert
			error={error}
			explain={explainCreateFoundationBuildError}
		/>
	);
};
