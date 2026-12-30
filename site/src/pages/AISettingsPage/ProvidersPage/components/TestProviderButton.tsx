import { useMutation } from "react-query";
import { getErrorMessage } from "#/api/errors";
import { testAIProviderMutation } from "#/api/queries/aiProviders";
import type { TestAIProviderRequest } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { Spinner } from "#/components/Spinner/Spinner";
import { toast } from "#/components/Toaster/toast";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";

type TestProviderButtonProps = {
	disabled: boolean;
	/** Called on click, so the test uses the form's current values. */
	getRequest: () => TestAIProviderRequest;
};

/** Tests the connection to an AI provider and reports the result in a toast. */
export const TestProviderButton: React.FC<TestProviderButtonProps> = ({
	disabled,
	getRequest,
}) => {
	const { mutate: testProvider, isPending } = useMutation({
		...testAIProviderMutation(),
		onSuccess: (result) => {
			if (result.ok) {
				toast.success("Provider connection succeeded.");
			} else {
				toast.error("Provider connection failed.", {
					description: result.message,
				});
			}
		},
		onError: (error) => {
			toast.error(
				getErrorMessage(error, "Failed to test the provider connection."),
			);
		},
	});

	return (
		<Tooltip>
			<TooltipTrigger asChild>
				<Button
					variant="outline"
					type="button"
					disabled={disabled || isPending}
					onClick={() => testProvider(getRequest())}
				>
					<Spinner loading={isPending} />
					Test connection
				</Button>
			</TooltipTrigger>
			<TooltipContent className="max-w-xs">
				Sends a request to the provider with the values in this form. Nothing is
				saved.
			</TooltipContent>
		</Tooltip>
	);
};
