import type { StoryContext } from "@storybook/react-vite";
import { useQueryClient } from "react-query";
import { spyOn } from "storybook/test";
import { API, withDefaultFeatures } from "#/api/api";
import { getAuthorizationKey } from "#/api/queries/authCheck";
import { hasFirstUserKey, meKey } from "#/api/queries/users";
import type { Entitlements } from "#/api/typesGenerated";
import { Toaster } from "#/components/Toaster/Toaster";
import { AuthProvider } from "#/contexts/auth/AuthProvider";
import {
	getPreferredProxy,
	ProxyContext,
	type ProxyContextValue,
} from "#/contexts/ProxyContext";
import { DashboardContext } from "#/modules/dashboard/DashboardProvider";
import { DeploymentConfigContext } from "#/modules/management/DeploymentConfigProvider";
import { OrganizationSettingsContext } from "#/modules/management/OrganizationSettingsLayout";
import { permissionChecks } from "#/modules/permissions";
import {
	MockAppearanceConfig,
	MockBuildInfo,
	MockDefaultOrganization,
	MockDeploymentConfig,
	MockEntitlements,
	MockOrganizationPermissions,
	MockProxyLatencies,
} from "./entities";

export const withDashboardProvider = (
	Story: React.FC,
	{ parameters }: StoryContext,
) => {
	const {
		features = [],
		experiments = [],
		showOrganizations = false,
		organizations = [MockDefaultOrganization],
		canViewOrganizationSettings = false,
		buildInfo = {},
		appearance: appearanceOverrides,
		entitlementWarnings = MockEntitlements.warnings,
	} = parameters;

	const entitlements: Entitlements = {
		...MockEntitlements,
		warnings: entitlementWarnings,
		has_license: features.length > 0,
		features: withDefaultFeatures(
			Object.fromEntries(
				features.map((feature) => {
					if (typeof feature === "string") {
						return [feature, { enabled: true, entitlement: "entitled" }];
					}
					const { name, ...values } = feature;
					return [name, { enabled: true, entitlement: "entitled", ...values }];
				}),
			),
		),
	};

	return (
		<DashboardContext.Provider
			value={{
				entitlements,
				experiments,
				appearance: appearanceOverrides
					? { ...MockAppearanceConfig, ...appearanceOverrides }
					: MockAppearanceConfig,
				buildInfo: {
					...MockBuildInfo,
					version: "v0.0.0-test",
					...buildInfo,
				},
				organizations,
				showOrganizations,
				canViewOrganizationSettings,
			}}
		>
			<Story />
		</DashboardContext.Provider>
	);
};

/** Keep the inbox subscription idle for the current story. */
export function mockInboxWatch() {
	spyOn(API.streams, "watchInboxNotifications").mockReturnValue({
		state: "disconnected",
		disconnect() {},
		reconnect() {},
		dispose() {},
	});
}

/** Provide an empty inbox for stories that include the navbar. */
export function mockEmptyInbox() {
	mockInboxWatch();
	spyOn(API, "getInboxNotifications").mockResolvedValue({
		notifications: [],
		unread_count: 0,
	});
}

type MessageEvent = Record<"data", string | ArrayBuffer>;
type CallbackFn = (ev?: MessageEvent | CloseEvent) => void;

// parameters.webSocket accepts two formats:
//
//   Array — events are delivered to every socket (backward-compatible):
//     webSocket: [{ event: "message", data: "..." }]
//
//   Record keyed by URL substring — events are delivered only to
//   sockets whose URL contains the key:
//     webSocket: {
//       "/api/v2/chats/": [{ event: "message", data: "..." }],
//       "/api/experimental/workspaceagents/": [{ event: "message", data: "..." }],
//     }
//
//   A close event may set `code` and `reason`, which default to 1000 and "".
export const withWebSocket = (
	Story: React.FC,
	{ parameters }: StoryContext,
) => {
	const param = parameters.webSocket;

	if (!param) {
		console.warn("You forgot to add `parameters.webSocket` to your story");
		return <Story />;
	}

	const isRouted = !Array.isArray(param);
	const broadcastEvents = isRouted ? [] : param;
	const routedEvents = isRouted ? param : {};

	window.WebSocket = class WebSocket {
		public readyState = 1;
		public binaryType = "blob";
		static OPEN = 1;

		#listeners = new Map<string, CallbackFn>();
		#callEventsDelay: number | undefined;
		#url: string;

		constructor(url?: string) {
			this.#url = url ?? "";
		}

		send() {}

		addEventListener(type: string, callback: CallbackFn) {
			this.#listeners.set(type, callback);

			// Determine which events this socket should receive.
			let events = broadcastEvents;
			if (isRouted) {
				const matchingKey = Object.keys(routedEvents).find((key) =>
					this.#url.includes(key),
				);
				events = matchingKey ? routedEvents[matchingKey] : [];
			}

			if (events.length === 0) {
				return;
			}

			// Runs when the last event listener is added
			clearTimeout(this.#callEventsDelay);
			this.#callEventsDelay = window.setTimeout(() => {
				for (const entry of events) {
					const callback = this.#listeners.get(entry.event);

					if (callback) {
						if (entry.event === "message") {
							// Fixtures describe text content, not frame types.
							callback({
								data:
									this.binaryType === "arraybuffer"
										? new TextEncoder().encode(entry.data).buffer
										: entry.data,
							});
						} else if (entry.event === "close") {
							callback(
								new CloseEvent("close", {
									code: entry.code ?? 1000,
									reason: entry.reason ?? "",
								}),
							);
						} else {
							callback();
						}
					}
				}
			}, 0);
		}

		removeEventListener(_type: string, _callback: CallbackFn) {}

		close() {}
	} as unknown as typeof WebSocket;

	return <Story />;
};

export const withDesktopViewport = (Story: React.FC) => (
	<div style={{ width: 1200, height: 800 }}>
		<Story />
	</div>
);

export const withAuthProvider = function WithAuthProvider(
	Story: React.FC,
	{ parameters }: StoryContext,
) {
	if (!parameters.user) {
		throw new Error("You forgot to add `parameters.user` to your story");
	}
	const queryClient = useQueryClient();
	queryClient.setQueryData(meKey, parameters.user);
	queryClient.setQueryData(hasFirstUserKey, true);
	queryClient.setQueryData(
		getAuthorizationKey({ checks: permissionChecks }),
		parameters.permissions ?? {},
	);

	return (
		<AuthProvider>
			<Story />
		</AuthProvider>
	);
};

export const withToaster = (Story: React.FC) => (
	<>
		<Story />
		<Toaster />
	</>
);

export const withOrganizationSettingsProvider = (Story: React.FC) => {
	return (
		<OrganizationSettingsContext.Provider
			value={{
				organizations: [MockDefaultOrganization],
				organizationPermissionsByOrganizationId: {
					[MockDefaultOrganization.id]: MockOrganizationPermissions,
				},
				organization: MockDefaultOrganization,
				organizationPermissions: MockOrganizationPermissions,
			}}
		>
			<DeploymentConfigContext.Provider
				value={{ deploymentConfig: MockDeploymentConfig }}
			>
				<Story />
			</DeploymentConfigContext.Provider>
		</OrganizationSettingsContext.Provider>
	);
};

export const withProxyProvider =
	(value?: Partial<ProxyContextValue>) => (Story: React.FC) => {
		return (
			<ProxyContext.Provider
				value={{
					latenciesLoaded: true,
					proxyLatencies: MockProxyLatencies,
					proxy: getPreferredProxy([], undefined),
					proxies: [],
					isLoading: false,
					isFetched: true,
					setProxy: () => {
						return;
					},
					clearProxy: () => {
						return;
					},
					refetchProxyLatencies: (): Date => {
						return new Date();
					},
					...value,
				}}
			>
				<Story />
			</ProxyContext.Provider>
		);
	};
