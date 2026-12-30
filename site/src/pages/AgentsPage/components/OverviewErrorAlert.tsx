import { cn } from "cn";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { RetryButton } from "#/components/RetryButton/RetryButton";

type OverviewErrorAlertProps = {
	error: string;
	isRetrying: boolean;
	onRetry: () => void;
	className?: string;
};

/** A compact overview error without request details or a stack trace. */
export const OverviewErrorAlert: React.FC<OverviewErrorAlertProps> = ({
	error,
	isRetrying,
	onRetry,
	className,
}) => (
	<ErrorAlert
		error={error}
		showDebugDetail={false}
		className={cn(
			"p-2",
			// Alert stacks its message and actions. These pull them onto one row.
			"[&>div>div]:items-center",
			"[&>div>div>div]:flex-row [&>div>div>div]:items-center [&>div>div>div]:gap-2",
			"[&_h2]:text-xs [&_svg]:mt-0 [&_svg]:size-3.5",
			className,
		)}
		actions={
			<RetryButton
				variant="outline"
				size="xs"
				isRetrying={isRetrying}
				onRetry={onRetry}
			/>
		}
	/>
);
