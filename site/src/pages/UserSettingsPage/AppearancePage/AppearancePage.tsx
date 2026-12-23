import { useMutation, useQuery, useQueryClient } from "react-query";
import {
	appearanceSettings,
	updateAppearanceSettings,
} from "#/api/queries/users";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import { useEmbeddedMetadata } from "#/hooks/useEmbeddedMetadata";
import { usePreferredColorScheme } from "#/theme/usePreferredColorScheme";
import { pageTitle } from "#/utils/page";
import { AppearanceForm } from "./AppearanceForm";

const AppearancePage: React.FC = () => {
	const queryClient = useQueryClient();
	const updateAppearanceSettingsMutation = useMutation(
		updateAppearanceSettings(queryClient),
	);

	const { metadata } = useEmbeddedMetadata();
	const appearanceSettingsQuery = useQuery(
		appearanceSettings(metadata.userAppearance),
	);
	const osColorScheme = usePreferredColorScheme();

	const title = <title>{pageTitle("Theme", "Settings")}</title>;

	if (appearanceSettingsQuery.isLoading) {
		return (
			<>
				{title}
				<Loader />
			</>
		);
	}

	if (!appearanceSettingsQuery.data) {
		return (
			<>
				{title}
				<ErrorAlert error={appearanceSettingsQuery.error} />
			</>
		);
	}

	return (
		<>
			{title}
			<AppearanceForm
				isUpdating={updateAppearanceSettingsMutation.isPending}
				error={updateAppearanceSettingsMutation.error}
				initialValues={appearanceSettingsQuery.data}
				activeScheme={osColorScheme}
				onSubmit={updateAppearanceSettingsMutation.mutate}
			/>
		</>
	);
};

export default AppearancePage;
