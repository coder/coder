import { Fragment, useEffect } from "react";
import { useMutation, useQueries, useQueryClient } from "react-query";
import { useSearchParams } from "react-router";
import { getErrorDetail } from "#/api/errors";
import {
	customNotificationTemplates,
	disableNotification,
	notificationDispatchMethods,
	selectTemplatesByGroup,
	systemNotificationTemplates,
	updateUserNotificationPreferences,
	userNotificationPreferences,
} from "#/api/queries/notifications";
import type { Experiment, NotificationTemplate } from "#/api/typesGenerated";
import { Loader } from "#/components/Loader/Loader";
import {
	SettingsHeader,
	SettingsHeaderDescription,
	SettingsHeaderTitle,
} from "#/components/SettingsHeader/SettingsHeader";
import { Switch } from "#/components/Switch/Switch";
import { toast } from "#/components/Toaster/toast";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import {
	castNotificationMethod,
	methodIcons,
	methodLabels,
	notificationIsDisabled,
	selectDisabledPreferences,
} from "#/modules/notifications/utils";
import type { Permissions } from "#/modules/permissions";
import { canViewFoundations } from "#/modules/permissions/foundations";
import { pageTitle } from "#/utils/page";

const NotificationsPage: React.FC = () => {
	const { user, permissions } = useAuthenticated();
	const { experiments } = useDashboard();
	const [
		disabledPreferences,
		systemTemplatesByGroup,
		customTemplatesByGroup,
		dispatchMethods,
	] = useQueries({
		queries: [
			{
				...userNotificationPreferences(user.id),
				select: selectDisabledPreferences,
			},
			{
				...systemNotificationTemplates(),
				select: (data: NotificationTemplate[]) => selectTemplatesByGroup(data),
			},
			{
				...customNotificationTemplates(),
				select: (data: NotificationTemplate[]) => selectTemplatesByGroup(data),
			},
			notificationDispatchMethods(),
		],
	});
	const queryClient = useQueryClient();
	const updatePreferences = useMutation(
		updateUserNotificationPreferences(user.id, queryClient),
	);

	// Notification emails contain a link to disable a specific notification
	// template. This functionality is achieved using the query string parameter
	// "disabled".
	const disableMutation = useMutation(
		disableNotification(user.id, queryClient),
	);
	const [searchParams] = useSearchParams();
	const disabledId = searchParams.get("disabled");
	useEffect(() => {
		if (!disabledId) {
			return;
		}
		searchParams.delete("disabled");
		disableMutation
			.mutateAsync(disabledId)
			.then(() => {
				toast.success("Notification has been disabled.");
			})
			.catch((error) => {
				toast.error("Error disabling notification.", {
					description: getErrorDetail(error),
				});
			});
	}, [searchParams, disabledId, disableMutation]);

	const ready =
		disabledPreferences.data &&
		systemTemplatesByGroup.data &&
		customTemplatesByGroup.data &&
		dispatchMethods.data;
	// Combine system and custom notification templates
	const allTemplatesByGroup = {
		...systemTemplatesByGroup.data,
		...customTemplatesByGroup.data,
	};

	return (
		<>
			<title>{pageTitle("Notifications", "Settings")}</title>

			<SettingsHeader>
				<SettingsHeaderTitle>Notifications</SettingsHeaderTitle>
				<SettingsHeaderDescription>
					Control which notifications you receive.
				</SettingsHeaderDescription>
			</SettingsHeader>

			{ready ? (
				<div className="flex flex-col gap-8">
					{Object.entries(allTemplatesByGroup).map(([group, templates]) => {
						if (!canSeeNotificationGroup(group, permissions, experiments)) {
							return null;
						}

						const allDisabled = templates.some((tpl) => {
							return notificationIsDisabled(disabledPreferences.data, tpl);
						});

						return (
							<article
								className="border rounded-lg overflow-hidden"
								key={group}
							>
								<div className="flex flex-col">
									<header className="flex items-center justify-start gap-2 bg-surface-secondary border-b px-4 py-3">
										<div className="flex items-center gap-2">
											<Switch
												id={group}
												checked={!allDisabled}
												onCheckedChange={async (checked) => {
													const updated = { ...disabledPreferences.data };
													for (const tpl of templates) {
														updated[tpl.id] = !checked;
													}
													await updatePreferences.mutateAsync(
														{
															template_disabled_map: updated,
														},
														{
															onSuccess: () => {
																toast.success(
																	"Notification preferences updated.",
																);
															},
															onError: (error) => {
																toast.error(
																	"Error updating notification preferences.",
																	{
																		description: getErrorDetail(error),
																	},
																);
															},
														},
													);
												}}
											/>
										</div>
										<label htmlFor={group} className="text-sm">
											{group}
										</label>
									</header>
									{templates.map((tmpl) => {
										const method = castNotificationMethod(
											tmpl.method || dispatchMethods.data.default,
										);
										const Icon = methodIcons[method];
										const label = methodLabels[method];

										const disabled = notificationIsDisabled(
											disabledPreferences.data,
											tmpl,
										);

										return (
											<Fragment key={tmpl.id}>
												<div className="flex items-center justify-between gap-3 px-4 py-3 not-last:border-b">
													<div className="flex items-center gap-2">
														<Switch
															id={tmpl.id}
															checked={!disabled}
															onCheckedChange={async (checked) => {
																await updatePreferences.mutateAsync(
																	{
																		template_disabled_map: {
																			...disabledPreferences.data,
																			[tmpl.id]: !checked,
																		},
																	},
																	{
																		onSuccess: () => {
																			toast.success(
																				"Notification preferences updated.",
																			);
																		},
																		onError: (error) => {
																			toast.error(
																				"Error updating notification preferences.",
																				{
																					description: getErrorDetail(error),
																				},
																			);
																		},
																	},
																);
															}}
														/>
														<label htmlFor={tmpl.id} className="text-sm">
															{tmpl.name}
														</label>
													</div>

													<Tooltip>
														<TooltipTrigger asChild>
															<button
																type="button"
																aria-label={label}
																className="m-0 flex items-center bg-transparent p-0 text-content-secondary rounded-sm focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link"
															>
																<Icon className="size-icon-sm" />
															</button>
														</TooltipTrigger>
														<TooltipContent side="bottom">
															Delivery via {label}
														</TooltipContent>
													</Tooltip>
												</div>
											</Fragment>
										);
									})}
								</div>
							</article>
						);
					})}
				</div>
			) : (
				<Loader />
			)}
		</>
	);
};

export default NotificationsPage;

function canSeeNotificationGroup(
	group: string,
	permissions: Permissions,
	experiments: readonly Experiment[],
): boolean {
	switch (group) {
		case "Template Events":
			return permissions.createTemplates;
		case "User Events":
			return permissions.createUser;
		case "Workspace Events":
		case "Chat Events":
		case "Custom Events":
		case "AI Cost Control Events":
			return true;
		case "AI Cost Control Admin Events":
			return permissions.createUser;
		case "Foundation Events":
			return canViewFoundations(experiments, permissions);
		default:
			return false;
	}
}
