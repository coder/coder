import { Outlet } from "react-router";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import NotFoundPage from "#/pages/NotFoundPage/NotFoundPage";

/**
 * Wraps the foundation routes, which do not exist until the foundations
 * experiment is enabled.
 */
export const RequireFoundationsExperiment: React.FC = () => {
	const { experiments } = useDashboard();
	return experiments.includes("foundations") ? <Outlet /> : <NotFoundPage />;
};
