import { getErrorMessageWithDetail } from "#/api/errors";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";

type AdvisoryErrorAlertProps = {
	title: string;
	error: unknown;
	/** What the failure means for the user. */
	children?: React.ReactNode;
};

/**
 * Reports a failed advisory check on the template's foundation settings. The
 * check informs the user but never blocks an action.
 */
export const AdvisoryErrorAlert: React.FC<AdvisoryErrorAlertProps> = ({
	title,
	error,
	children,
}) => {
	return (
		<Alert severity="warning">
			<AlertTitle>{title}</AlertTitle>
			<AlertDescription>
				{getErrorMessageWithDetail(error, "Something went wrong.")} {children}
			</AlertDescription>
		</Alert>
	);
};
