import type {
	AIProvider,
	AIProviderBedrockProtocol,
	AIProviderBedrockSettings,
	AIProviderClaudePlatformAWSSettings,
	AIProviderKeyMutation,
	AIProviderSettings,
	AIProviderType,
	CreateAIProviderRequest,
	TestAIProviderRequest,
	UpdateAIProviderRequest,
} from "#/api/typesGenerated";
import {
	AIProviderClaudePlatformAWSSettingsVersion,
	AIProviderSettingsTypeClaudePlatformAWS,
} from "#/api/typesGenerated";
import { getProviderIcon } from "#/modules/aiModels/ProviderIcon";
import { CLAUDE_PLATFORM_DISPLAY_TYPE } from "./claudePlatform";
import {
	type ProviderFormValues,
	parseBedrockRegionFromBaseUrl,
	SAVED_CREDENTIAL_MASK,
} from "./ProviderForm";

/** Drop placeholder masks so they don't round-trip back to the API. */
const sanitizeCredential = (
	value: string,
	...extraMasks: (string | undefined)[]
): string => {
	const trimmed = value.trim();
	if (trimmed === "" || trimmed === SAVED_CREDENTIAL_MASK) {
		return "";
	}
	if (extraMasks.some((m) => m !== undefined && m === trimmed)) {
		return "";
	}
	return trimmed;
};

// The generated `AIProviderSettings` interface is empty (the Go side uses
// a custom marshaler), so we redeclare the structural wire shape here.
const BEDROCK_SETTINGS_TYPE = "bedrock";
const BEDROCK_SETTINGS_VERSION = 1;

type ProviderDisplayType = AIProviderType | typeof CLAUDE_PLATFORM_DISPLAY_TYPE;

type BedrockSettingsWire = AIProviderBedrockSettings & {
	_type: typeof BEDROCK_SETTINGS_TYPE;
	_version: typeof BEDROCK_SETTINGS_VERSION;
};

type ClaudePlatformSettingsWire = AIProviderClaudePlatformAWSSettings & {
	_type: typeof AIProviderSettingsTypeClaudePlatformAWS;
	_version: typeof AIProviderClaudePlatformAWSSettingsVersion;
};

type SettingsWire = AIProviderSettings &
	Partial<AIProviderBedrockSettings> &
	Partial<AIProviderClaudePlatformAWSSettings> & {
		_type?: string;
		_version?: number;
	};

// Bedrock providers are identified by the settings discriminator. The
// generated type marks settings as non-null, but Go serializes zero settings
// as JSON `null`.
export const isBedrockProvider = (provider: AIProvider): boolean => {
	if (provider.type !== "anthropic" && provider.type !== "bedrock") {
		return false;
	}
	const s = provider.settings as SettingsWire | null;
	return s !== null && s._type === BEDROCK_SETTINGS_TYPE;
};

export const isClaudePlatformProvider = (
	provider: AIProvider,
): provider is AIProvider & {
	type: "anthropic";
	settings: SettingsWire & {
		_type: typeof AIProviderSettingsTypeClaudePlatformAWS;
	};
} => {
	if (provider.type !== "anthropic") {
		return false;
	}
	const s = provider.settings as SettingsWire | null;
	return s !== null && s._type === AIProviderSettingsTypeClaudePlatformAWS;
};

// Server-generated STS external ID; read-only for Bedrock providers.
export const bedrockExternalId = (provider: AIProvider): string | undefined => {
	if (!isBedrockProvider(provider)) {
		return undefined;
	}
	const s = provider.settings as SettingsWire | null;
	return s?.external_id || undefined;
};

export const hasBedrockStoredCredentials = (provider: AIProvider): boolean => {
	if (!isBedrockProvider(provider)) {
		return false;
	}
	// Bedrock secrets are write-only. The server only persists Bedrock
	// settings if credentials were supplied, so presence implies "on file".
	return true;
};

const parseProviderHost = (url: string): string => {
	try {
		return new URL(url).host.toLowerCase();
	} catch {
		return "";
	}
};

// Preset types can be recovered from a saved generic OpenAI provider's
// base_url. Matches the bare domain or any subdomain. Azure assigns
// per-resource subdomains such as my-resource.openai.azure.com.
const displayTypeHosts: ReadonlyArray<[string, AIProviderType]> = [
	["openai.azure.com", "azure"],
	["generativelanguage.googleapis.com", "google"],
	["openrouter.ai", "openrouter"],
	["ai-gateway.vercel.sh", "vercel"],
];

const matchesHost = (host: string, suffix: string): boolean =>
	host === suffix || host.endsWith(`.${suffix}`);

// Determines which UI provider type to show for a saved provider. Bedrock and
// Claude Platform are detected via settings. Explicit stored types are
// authoritative. Generic `openai` rows fall back to host inference from known
// preset endpoints; unrecognized hosts stay as `openai`.
export const getProviderDisplayType = (
	provider: AIProvider,
): ProviderDisplayType => {
	if (isBedrockProvider(provider)) {
		return "bedrock";
	}
	if (isClaudePlatformProvider(provider)) {
		return CLAUDE_PLATFORM_DISPLAY_TYPE;
	}
	if (provider.type !== "openai") {
		return provider.type;
	}
	const host = parseProviderHost(provider.base_url ?? "");
	const match = displayTypeHosts.find(([h]) => matchesHost(host, h));
	return match?.[1] ?? provider.type;
};

const buildBedrockSettings = (
	protocol: AIProviderBedrockProtocol,
	region: string | undefined,
	model: string,
	smallFastModel: string,
	accessKey: string,
	accessKeySecret: string,
	roleArn: string,
): BedrockSettingsWire => {
	// Mantle is a passthrough protocol: the client sends the model, so the
	// provider omits the model fields. The protocol is always emitted so the
	// stored settings state it explicitly instead of relying on an absent
	// value resolving to InvokeModel server-side.
	const isMantle = protocol === "mantle";
	return {
		_type: BEDROCK_SETTINGS_TYPE,
		_version: BEDROCK_SETTINGS_VERSION,
		...(region ? { region } : {}),
		protocol,
		...(isMantle ? {} : { model, small_fast_model: smallFastModel }),
		...(accessKey ? { access_key: accessKey } : {}),
		...(accessKeySecret ? { access_key_secret: accessKeySecret } : {}),
		...(roleArn ? { role_arn: roleArn } : {}),
	};
};

const claudePlatformSettingsFromValues = (
	values: ProviderFormValues,
): ClaudePlatformSettingsWire => ({
	_type: AIProviderSettingsTypeClaudePlatformAWS,
	_version: AIProviderClaudePlatformAWSSettingsVersion,
	region: values.claudePlatformRegion.trim(),
	workspace_id: values.claudePlatformWorkspaceId.trim(),
});

// Bedrock credentials live in `settings`; openai/anthropic keys go in
// `api_keys`. `display_name` is omitted when blank so the server stores
// NULL and the UI falls back to `name`.
export const providerFormValuesToCreate = (
	values: ProviderFormValues,
): CreateAIProviderRequest => {
	const displayName = values.displayName.trim();
	const icon = values.icon.trim();
	const base: Omit<CreateAIProviderRequest, "type"> = {
		name: values.name.trim(),
		...(displayName ? { display_name: displayName } : {}),
		...(icon ? { icon } : {}),
		base_url: values.baseUrl.trim(),
		enabled: values.enabled,
	};

	if (values.type === "bedrock") {
		const region = parseBedrockRegionFromBaseUrl(base.base_url);
		const settings = buildBedrockSettings(
			values.protocol,
			region,
			values.model.trim(),
			values.smallFastModel.trim(),
			sanitizeCredential(values.accessKey),
			sanitizeCredential(values.accessKeySecret),
			values.roleArn.trim(),
		);
		return {
			type: "bedrock",
			...base,
			settings: settings as AIProviderSettings,
		};
	}

	if (values.type === "copilot") {
		return { type: "copilot", ...base };
	}

	const apiKey = sanitizeCredential(values.apiKey);
	// `""` is unreachable here (Yup blocks it, Bedrock and Copilot branched
	// out), but the union still includes it; narrow so TS stays honest.
	if (values.type === "") {
		throw new Error("provider type is required");
	}
	const settings =
		values.authMethod === "claude_platform_aws"
			? claudePlatformSettingsFromValues(values)
			: undefined;
	return {
		type: values.type,
		...base,
		...(apiKey ? { api_keys: [apiKey] } : {}),
		...(settings ? { settings } : {}),
	};
};

const apiKeyMutationsFromValues = (
	values: ProviderFormValues,
	existingProvider?: AIProvider,
): AIProviderKeyMutation[] => {
	const savedKeys = existingProvider?.api_keys ?? [];
	// If the user didn't touch the input, the form still holds the seeded
	// mask and sanitizes to `""` (no rotation).
	const newApiKey = sanitizeCredential(values.apiKey, savedKeys[0]?.masked);
	// A new key goes out as the plaintext alone, without the saved keys' ids.
	// The backend rejects sending both fields on the same entry today.
	return newApiKey === ""
		? savedKeys.map((k) => ({ id: k.id }))
		: [{ api_key: newApiKey }];
};

// Bedrock secrets follow an "empty = keep" contract: blank inputs are
// omitted and the server leaves them unchanged. OpenAI/Anthropic keys ship
// as a declarative list: `{ id }` retains a saved key, `{ api_key }` inserts
// a new one, and any saved id missing from the list is deleted.
export const providerFormValuesToUpdate = (
	values: ProviderFormValues,
	existingProvider: AIProvider,
): UpdateAIProviderRequest => {
	const base: UpdateAIProviderRequest = {
		display_name: values.displayName.trim(),
		icon: values.icon.trim(),
		enabled: values.enabled,
		base_url: values.baseUrl.trim(),
	};

	if (values.type === "copilot") {
		return base;
	}

	if (values.type !== "bedrock") {
		const settings =
			values.authMethod === "claude_platform_aws"
				? claudePlatformSettingsFromValues(values)
				: undefined;
		return {
			...base,
			api_keys: apiKeyMutationsFromValues(values, existingProvider),
			...(settings ? { settings } : {}),
		};
	}

	const newAccessKey = sanitizeCredential(values.accessKey);
	const newAccessKeySecret = sanitizeCredential(values.accessKeySecret);
	// Yup enforces "both keys together"; if both survived the mask filter,
	// the user is rotating credentials.
	const credentialsChanged = newAccessKey !== "" && newAccessKeySecret !== "";

	// Yup blocks non-canonical Bedrock URLs upstream, so any `undefined`
	// region here is a real bug that should surface, not be papered over.
	const region = parseBedrockRegionFromBaseUrl(base.base_url ?? "");

	const settings = buildBedrockSettings(
		values.protocol,
		region,
		values.model.trim(),
		values.smallFastModel.trim(),
		credentialsChanged ? newAccessKey : "",
		credentialsChanged ? newAccessKeySecret : "",
		values.roleArn.trim(),
	);

	return { ...base, settings: settings as AIProviderSettings };
};

// A test uses the keys a save would leave on the provider.
export const providerFormValuesToTest = (
	values: ProviderFormValues,
	existingProvider?: AIProvider,
): TestAIProviderRequest => {
	if (values.type === "") {
		throw new Error("provider type is required");
	}
	const settings =
		values.authMethod === "claude_platform_aws"
			? claudePlatformSettingsFromValues(values)
			: undefined;
	return {
		...(existingProvider ? { provider_id: existingProvider.id } : {}),
		type: values.type,
		base_url: values.baseUrl.trim(),
		api_keys: apiKeyMutationsFromValues(values, existingProvider),
		...(settings ? { settings } : {}),
	};
};

// `name` is immutable on the server and the edit form hides it; we seed
// it anyway so the form values stay aligned with `ProviderFormValues`.
// `displayName` falls back to the slug for providers that never had one set.
export const aiProviderToFormValues = (
	provider: AIProvider,
): Partial<ProviderFormValues> => {
	const displayName = provider.display_name || provider.name;
	if (isBedrockProvider(provider)) {
		const s = (provider.settings as SettingsWire | null) ?? {};
		// An empty or missing protocol resolves to InvokeModel (legacy rows),
		// mirroring the backend. Any other stored value passes through unchanged
		// rather than being collapsed to InvokeModel.
		const protocol: AIProviderBedrockProtocol = s.protocol || "invoke-model";
		return {
			type: "bedrock",
			name: provider.name,
			displayName,
			icon: provider.icon || (getProviderIcon("bedrock") ?? ""),
			baseUrl: provider.base_url,
			protocol,
			// Mantle providers store no model fields, so these resolve to "".
			model: s.model ?? "",
			smallFastModel: s.small_fast_model ?? "",
			accessKey: "",
			accessKeySecret: "",
			roleArn: s.role_arn ?? "",
			enabled: provider.enabled,
		};
	}

	if (provider.type === "copilot") {
		return {
			type: "copilot",
			name: provider.name,
			displayName,
			icon: provider.icon || (getProviderIcon("copilot") ?? ""),
			baseUrl: provider.base_url,
			enabled: provider.enabled,
		};
	}

	if (isClaudePlatformProvider(provider)) {
		const s = provider.settings;
		return {
			type: "anthropic",
			authMethod: "claude_platform_aws",
			name: provider.name,
			displayName,
			icon:
				provider.icon || (getProviderIcon(CLAUDE_PLATFORM_DISPLAY_TYPE) ?? ""),
			baseUrl: provider.base_url,
			claudePlatformRegion: s.region ?? "",
			claudePlatformWorkspaceId: s.workspace_id ?? "",
			accessKey: "",
			accessKeySecret: "",
			roleArn: "",
			apiKey: "",
			enabled: provider.enabled,
		};
	}

	const displayType = getProviderDisplayType(provider);
	// The synthetic Claude Platform display type maps back to the provider type
	// it is an authentication method on.
	const type: AIProviderType =
		displayType === CLAUDE_PLATFORM_DISPLAY_TYPE ? "anthropic" : displayType;
	return {
		type,
		name: provider.name,
		displayName,
		icon: provider.icon || (getProviderIcon(displayType) ?? ""),
		baseUrl: provider.base_url,
		apiKey: "",
		enabled: provider.enabled,
	};
};
