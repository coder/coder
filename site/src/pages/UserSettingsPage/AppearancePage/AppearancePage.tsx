import { useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import {
	appearanceSettings,
	updateAppearanceSettings,
} from "#/api/queries/users";
import type { UpdateUserAppearanceSettingsRequest } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import { useEmbeddedMetadata } from "#/hooks/useEmbeddedMetadata";
import { usePreferredColorScheme } from "#/theme/usePreferredColorScheme";
import { pageTitle } from "#/utils/page";
import { AppearanceForm } from "./AppearanceForm";

type MutateAppearanceSettings = (
	values: UpdateUserAppearanceSettingsRequest,
	options: { onSettled: () => void },
) => void;

export const useQueuedAppearanceSubmit = (mutate: MutateAppearanceSettings) => {
	const submitInFlightRef = useRef(false);
	const pendingSubmitRef = useRef<UpdateUserAppearanceSettingsRequest | null>(
		null,
	);

	const fireSubmit = (values: UpdateUserAppearanceSettingsRequest) => {
		submitInFlightRef.current = true;
		mutate(values, {
			onSettled: () => {
				const queued = pendingSubmitRef.current;
				pendingSubmitRef.current = null;
				if (queued !== null) {
					fireSubmit(queued);
					return;
				}
				submitInFlightRef.current = false;
			},
		});
	};

	return (values: UpdateUserAppearanceSettingsRequest) => {
		if (submitInFlightRef.current) {
			pendingSubmitRef.current = values;
			return;
		}

		fireSubmit(values);
	};
};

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
	const [queuedValues, setQueuedValues] = useState<
		UpdateUserAppearanceSettingsRequest | undefined
	>();
	const submitAppearanceSettings = useQueuedAppearanceSubmit(
		(values, options) => {
			updateAppearanceSettingsMutation.mutate(values, {
				onSettled: () => {
					setQueuedValues((current) => {
						if (current === values) {
							return undefined;
						}
						return current;
					});
					options.onSettled();
				},
			});
		},
	);

	const handleSubmit = (values: UpdateUserAppearanceSettingsRequest) => {
		setQueuedValues(values);
		submitAppearanceSettings(values);
	};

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

	let currentValues = appearanceSettingsQuery.data;
	if (queuedValues) {
		currentValues = {
			...currentValues,
			...queuedValues,
			terminal_font_size:
				queuedValues.terminal_font_size ?? currentValues.terminal_font_size,
		};
	}

	return (
		<>
			{title}
			<AppearanceForm
				isUpdating={updateAppearanceSettingsMutation.isPending}
				error={updateAppearanceSettingsMutation.error}
				initialValues={currentValues}
				activeScheme={osColorScheme}
				onSubmit={handleSubmit}
			/>
		</>
	);
};

export default AppearancePage;
