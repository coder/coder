import "./theme/globalFonts";
import { StrictMode } from "react";
import { RouterProvider } from "react-router";
import { AppProviders } from "./AppProviders";
import { router } from "./router";

export const App: React.FC = () => {
	return (
		<StrictMode>
			<AppProviders>
				{/* If you're wondering where the global error boundary is,
				    it's connected to the router */}
				<RouterProvider router={router} />
			</AppProviders>
		</StrictMode>
	);
};
