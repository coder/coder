import { Outlet } from "react-router";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import NotFoundPage from "#/pages/NotFoundPage/NotFoundPage";

/** Renders the Foundations routes when the foundations experiment is on. */
const RequireFoundations: React.FC = () => {
	const { experiments } = useDashboard();

	if (!experiments.includes("foundations")) {
		return <NotFoundPage />;
	}

	return <Outlet />;
};

export default RequireFoundations;
