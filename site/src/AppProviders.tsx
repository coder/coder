import { ReactQueryDevtools } from "@tanstack/react-query-devtools";
import { useEffect, useState } from "react";
import { QueryClient, QueryClientProvider } from "react-query";
import {
	TOOLTIP_DELAY_DURATION,
	TooltipProvider,
} from "#/components/Tooltip/Tooltip";
import { Toaster } from "./components/Toaster/Toaster";
import { AuthProvider } from "./contexts/auth/AuthProvider";
import { DiffsWorkerPoolProvider } from "./contexts/DiffsWorkerPoolProvider";
import { ThemeProvider } from "./contexts/ThemeProvider";

const defaultQueryClient = new QueryClient({
	defaultOptions: {
		queries: {
			retry: false,
			refetchOnWindowFocus: false,
		},
	},
});

type AppProvidersProps = {
	children: React.ReactNode;
	queryClient?: QueryClient;
};

/**
 * The providers every page renders under. Kept apart from App.tsx so tests
 * can render them without importing the router and the pages it imports
 * statically.
 */
export const AppProviders: React.FC<AppProvidersProps> = ({
	children,
	queryClient = defaultQueryClient,
}) => {
	// https://tanstack.com/query/v4/docs/react/devtools
	const [showDevtools, setShowDevtools] = useState(false);

	useEffect(() => {
		// Don't want to throw away the previous devtools value if some other
		// extension added something already
		const devtoolsBeforeSync = window.toggleDevtools;
		window.toggleDevtools = () => {
			devtoolsBeforeSync?.();
			setShowDevtools((current) => !current);
		};

		return () => {
			window.toggleDevtools = devtoolsBeforeSync;
		};
	}, []);

	return (
		<QueryClientProvider client={queryClient}>
			<DiffsWorkerPoolProvider>
				<AuthProvider>
					<ThemeProvider>
						<TooltipProvider delayDuration={TOOLTIP_DELAY_DURATION}>
							{children}
							<Toaster />
						</TooltipProvider>
					</ThemeProvider>
				</AuthProvider>
			</DiffsWorkerPoolProvider>
			{showDevtools && <ReactQueryDevtools initialIsOpen={showDevtools} />}
		</QueryClientProvider>
	);
};
