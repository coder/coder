import type { UseQueryResult } from "react-query";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { RetryButton } from "#/components/RetryButton/RetryButton";

type QueryErrorAlertProps = {
	query: Pick<UseQueryResult<unknown>, "error" | "isFetching" | "refetch">;
	retryLabel: string;
};

/** Shows a query's error with a button that refetches it. */
export const QueryErrorAlert: React.FC<QueryErrorAlertProps> = ({
	query,
	retryLabel,
}) => (
	<ErrorAlert
		error={query.error}
		actions={
			<RetryButton
				size="sm"
				variant="outline"
				aria-label={retryLabel}
				isRetrying={query.isFetching}
				onRetry={() => {
					void query.refetch();
				}}
			/>
		}
	/>
);
