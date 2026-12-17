import { Outlet } from "react-router";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { canViewFoundations } from "#/modules/permissions/foundations";
import NotFoundPage from "#/pages/NotFoundPage/NotFoundPage";

/** Renders the Foundations routes for a user who can see them. */
const RequireFoundations: React.FC = () => {
	const { experiments } = useDashboard();
	const { permissions } = useAuthenticated();

	if (!canViewFoundations(experiments, permissions)) {
		return <NotFoundPage />;
	}

	return <Outlet />;
};

export default RequireFoundations;
