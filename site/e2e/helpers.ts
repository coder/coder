import { type ChildProcess, execFileSync, spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { once } from "node:events";
import type { Server } from "node:http";
import net from "node:net";
import path from "node:path";
import { Duplex } from "node:stream";
import { type BrowserContext, expect, type Page, test } from "@playwright/test";
import express from "express";
import capitalize from "lodash/capitalize";
import * as ssh from "ssh2";
import { API } from "#/api/api";
import type {
	UpdateTemplateMeta,
	Workspace,
	WorkspaceBuildParameter,
	WorkspaceStatus,
} from "#/api/typesGenerated";
import { TarWriter } from "#/utils/tar";
import {
	agentPProfPort,
	coderBinary,
	coderPort,
	defaultOrganizationName,
	defaultPassword,
	license,
	premiumTestsRequired,
	prometheusPort,
	requireTerraformTests,
	users,
} from "./constants";
import { expectUrl } from "./expectUrl";
import {
	Agent,
	type App,
	type ApplyComplete,
	AppSharingLevel,
	type ExternalAuthProviderResource,
	type GraphComplete,
	type InitComplete,
	type ParseComplete,
	type PlanComplete,
	type Resource,
	Response,
	type RichParameter,
} from "./provisionerGenerated";

/**
 * requiresLicense will skip the test if we're not running with a license added
 */
export function requiresLicense() {
	if (premiumTestsRequired) {
		return;
	}

	test.skip(!license);
}

export function requiresUnlicensed() {
	test.skip(license.length > 0);
}

/**
 * requireTerraformProvisioner by default is enabled.
 */
export function requireTerraformProvisioner() {
	test.skip(!requireTerraformTests);
}

export type LoginOptions = {
	username: string;
	email: string;
	password: string;
};

// The current user is stashed on the Playwright context under a symbol key so
// helpers can read it back without reaching for `any`.
type ContextWithUser = BrowserContext &
	Record<symbol, LoginOptions | undefined>;

export async function login(page: Page, options: LoginOptions = users.owner) {
	const ctx = page.context();
	(ctx as ContextWithUser)[Symbol.for("currentUser")] = undefined;
	await ctx.clearCookies();
	await page.goto("/login", { waitUntil: "domcontentloaded" });
	await page.getByLabel("Email").fill(options.email);
	await page.getByLabel("Password").fill(options.password);
	await page.getByRole("button", { name: "Sign in" }).click();
	// Sign-in triggers a hard navigation to "/", then React Router
	// client-side redirects to "/workspaces" without firing a load event.
	// waitForURL alone resolves on the URL change, before WorkspacesPage
	// has mounted. The title check is the actual synchronization point:
	// it retries until the page component renders. Removing either wait
	// reintroduces a navigation race in tests that goto() right after
	// login. See https://github.com/coder/coder/pull/27107.
	await page.waitForURL((url) => url.pathname === "/workspaces");
	await expect(page).toHaveTitle("Workspaces - Coder");
	(ctx as ContextWithUser)[Symbol.for("currentUser")] = options;
}

function currentUser(page: Page): LoginOptions {
	const ctx = page.context();
	const user = (ctx as ContextWithUser)[Symbol.for("currentUser")];

	if (!user) {
		throw new Error("page context does not have a user. did you call `login`?");
	}

	return user;
}

type CreateWorkspaceOptions = {
	richParameters?: RichParameter[];
	buildParameters?: WorkspaceBuildParameter[];
	useExternalAuth?: boolean;
};

/**
 * createWorkspace creates a workspace for a template. It does not wait for it
 * to be running, but it does navigate to the page.
 */
export const createWorkspace = async (
	page: Page,
	template: string | { organization: string; name: string },
	options: CreateWorkspaceOptions = {},
): Promise<string> => {
	const {
		richParameters = [],
		buildParameters = [],
		useExternalAuth,
	} = options;

	const templatePath =
		typeof template === "string"
			? template
			: `${template.organization}/${template.name}`;

	await page.goto(`/templates/${templatePath}/workspace`, {
		waitUntil: "domcontentloaded",
	});
	await expectUrl(page).toHavePathName(`/templates/${templatePath}/workspace`);

	const name = randomName();
	await page.getByLabel("name").fill(name);

	if (buildParameters.length > 0) {
		await page.waitForSelector("form", { state: "visible" });
	}

	await fillParameters(page, richParameters, buildParameters);

	if (useExternalAuth) {
		// Create a new context for the popup which will be created when clicking the button
		const popupPromise = page.waitForEvent("popup");

		// Find the "Login with <Provider>" button
		const externalAuthLoginButton = page
			.getByRole("button")
			.getByText("Login with GitHub");
		await expect(externalAuthLoginButton).toBeVisible();

		// Click it
		await externalAuthLoginButton.click();

		// Wait for authentication to occur
		const popup = await popupPromise;
		await popup.waitForSelector("text=You are now authenticated.");
	}

	await page.getByRole("button", { name: /create workspace/i }).click();

	const user = currentUser(page);
	await expectUrl(page).toHavePathName(`/@${user.username}/${name}`);

	await page.waitForSelector("text=Workspace status: Running", {
		state: "visible",
	});
	return name;
};

export const verifyParameters = async (
	page: Page,
	workspaceName: string,
	richParameters: RichParameter[],
	expectedBuildParameters: WorkspaceBuildParameter[],
) => {
	const user = currentUser(page);
	const settingsPath = `/@${user.username}/${workspaceName}/settings/parameters`;
	// Defaults can match before hydration. Only accept data requested by the
	// settings page, not an in-flight refetch from the previous workspace page.
	const waitForData = async (path: string | Promise<string>) => {
		const request = await page.waitForRequest(
			async (req) =>
				req.method() === "GET" &&
				new URL(page.url()).pathname === settingsPath &&
				new URL(req.url()).pathname === (await path),
			{ timeout: 15_000 },
		);
		const response = await request.response();
		if (!response?.ok()) {
			throw new Error(
				`Failed to load ${await path}: ${response?.status() ?? request.failure()?.errorText}`,
			);
		}
		return response;
	};
	// Register both waits before navigation, even if the build request finishes
	// before Playwright has parsed the workspace response.
	const parametersPath = waitForData(
		`/api/v2/users/${user.username}/workspace/${workspaceName}`,
	).then(async (response) => {
		const workspace: Workspace = await response.json();
		return `/api/v2/workspacebuilds/${workspace.latest_build.id}/parameters`;
	});
	await Promise.all([
		parametersPath,
		waitForData(parametersPath).then((response) => response.finished()),
		page.goto(settingsPath, { waitUntil: "domcontentloaded" }),
	]);

	await Promise.all(
		expectedBuildParameters.map(
			async (buildParameter: WorkspaceBuildParameter) => {
				const richParameter = richParameters.find(
					(richParam) => richParam.name === buildParameter.name,
				);
				if (!richParameter) {
					throw new Error(
						"build parameter is expected to be present in rich parameter schema",
					);
				}

				const parameterLabel = page.getByTestId(
					`parameter-field-${richParameter.displayName}`,
				);

				await expect(parameterLabel).toBeVisible({
					timeout: 10_000,
				});

				if (richParameter.options.length > 0) {
					const parameterValue = parameterLabel.getByLabel(
						buildParameter.value,
					);
					await expect(parameterValue).toBeChecked({ timeout: 15_000 });
					return;
				}

				switch (richParameter.type) {
					case "bool":
						{
							// Use auto-retrying assertions to avoid capturing
							// a stale default value before data hydration
							// completes.
							const parameterField = parameterLabel.locator("input");
							if (buildParameter.value === "true") {
								await expect(parameterField).toBeChecked({
									timeout: 15_000,
								});
							} else if (buildParameter.value === "false") {
								await expect(parameterField).not.toBeChecked({
									timeout: 15_000,
								});
							} else {
								throw new Error(
									`Invalid boolean build parameter value: ${buildParameter.value}`,
								);
							}
						}
						break;
					case "string":
					case "number":
						{
							const parameterField = parameterLabel.locator("input").first();
							// Dynamic parameters can hydrate after initial render with
							// stale or empty values. Retry with a longer timeout to
							// allow the page to settle.
							await expect(parameterField).toHaveValue(buildParameter.value, {
								timeout: 15_000,
							});
						}
						break;
					default:
						// Some types like `list(string)` are not tested
						throw new Error("not implemented yet");
				}
			},
		),
	);
};

/**
 * StarterTemplates are ids of starter templates that can be used in place of
 * the responses payload. These starter templates will require real provisioners.
 */
export enum StarterTemplates {
	STARTER_DOCKER = "docker",
}

function isStarterTemplate(
	input: EchoProvisionerResponses | StarterTemplates | undefined,
): input is StarterTemplates {
	if (!input) {
		return false;
	}
	return typeof input === "string";
}

/**
 * createTemplate navigates to the /templates/new page and uploads a template
 * with the resources provided in the responses argument.
 */
export const createTemplate = async (
	page: Page,
	responses?: EchoProvisionerResponses | StarterTemplates,
	orgName = defaultOrganizationName,
): Promise<string> => {
	let path = "/templates/new";
	if (isStarterTemplate(responses)) {
		path += `?exampleId=${responses}`;
	} else {
		// The form page will read this value and use it as the default type.
		path += "?provisioner_type=echo";
	}

	await page.goto(path, { waitUntil: "domcontentloaded" });
	await expectUrl(page).toHavePathName("/templates/new");

	if (!isStarterTemplate(responses)) {
		await page.getByTestId("file-upload").setInputFiles({
			buffer: await createTemplateVersionTar(responses),
			mimeType: "application/x-tar",
			name: "template.tar",
		});
		// setInputFiles triggers the upload API call through React's
		// onChange handler, but the call is fire-and-forget (not awaited
		// in the component chain). Wait for the upload to finish so
		// uploadedFile.hash is available when the form submits.
		await expect(
			page.getByRole("button", { name: "Remove file" }),
		).toBeVisible();
	}

	// If the organization picker is present on the page, select the default
	// organization.
	const orgPicker = page.getByLabel("Belongs to *");
	const organizationsEnabled = await orgPicker.isVisible();
	if (organizationsEnabled) {
		if (orgName !== defaultOrganizationName) {
			throw new Error(
				`No provisioners registered for ${orgName}, creating this template will fail`,
			);
		}

		// The organization picker will be disabled if there is only one option.
		const pickerIsDisabled = await orgPicker.isDisabled();
		if (!pickerIsDisabled) {
			await orgPicker.click();
			await page.getByText(orgName, { exact: true }).click();
		}
	}

	const name = randomName();
	await page.getByLabel("Name *").fill(name);
	await page.getByRole("button", { name: /save/i }).click();
	await expectUrl(page).toHavePathName(
		organizationsEnabled
			? `/templates/${orgName}/${name}/files`
			: `/templates/${name}/files`,
		{
			timeout: 30000,
		},
	);
	return name;
};

/**
 * createGroup navigates to the /groups/create page and creates a group with a
 * random name.
 */
export const createGroup = async (
	page: Page,
	organization?: string,
): Promise<string> => {
	const prefix = organization
		? `/organizations/${organization}`
		: "/deployment";
	await page.goto(`${prefix}/groups/create`, {
		waitUntil: "domcontentloaded",
	});
	await expectUrl(page).toHavePathName(`${prefix}/groups/create`);

	const name = randomName();
	await page.getByLabel("Name", { exact: true }).fill(name);
	await page.getByRole("button", { name: /save/i }).click();
	await expectUrl(page).toHavePathName(`${prefix}/groups/${name}`);
	return name;
};

/**
 * sshIntoWorkspace spawns a Coder SSH process and a client connected to it.
 */
export const sshIntoWorkspace = async (
	page: Page,
	workspace: string,
	binaryPath = coderBinary,
	binaryArgs: string[] = [],
): Promise<ssh.Client> => {
	const sessionToken = await findSessionToken(page);
	return new Promise<ssh.Client>((resolve, reject) => {
		const cp = spawn(binaryPath, [...binaryArgs, "ssh", "--stdio", workspace], {
			env: {
				...process.env,
				CODER_SESSION_TOKEN: sessionToken,
				CODER_URL: `http://localhost:${coderPort}`,
			},
		});
		cp.on("error", (err) => reject(err));
		const proxyStream = new Duplex({
			read: (size) => {
				return cp.stdout.read(Math.min(size, cp.stdout.readableLength));
			},
			write: cp.stdin.write.bind(cp.stdin),
		});
		cp.stderr.on("data", (data) => console.info(data.toString()));
		cp.stdout.on("readable", (...args) => {
			proxyStream.emit("readable", ...args);
			if (cp.stdout.readableLength > 0) {
				proxyStream.emit("data", cp.stdout.read());
			}
		});
		const client = new ssh.Client();
		client.connect({
			sock: proxyStream,
			username: "coder",
		});
		client.on("error", (err) => reject(err));
		client.on("ready", () => {
			resolve(client);
		});
	});
};

export const stopWorkspace = async (page: Page, workspaceName: string) => {
	const user = currentUser(page);
	await page.goto(`/@${user.username}/${workspaceName}`, {
		waitUntil: "domcontentloaded",
	});

	await page.getByTestId("workspace-stop-button").click();

	await page.waitForSelector("text=Workspace status: Stopped", {
		state: "visible",
	});
};

export const startWorkspaceWithEphemeralParameters = async (
	page: Page,
	workspaceName: string,
	richParameters: RichParameter[] = [],
	buildParameters: WorkspaceBuildParameter[] = [],
) => {
	const user = currentUser(page);
	await page.goto(`/@${user.username}/${workspaceName}`, {
		waitUntil: "domcontentloaded",
	});

	await page.getByTestId("workspace-start").click();
	await page.getByTestId("workspace-parameters").click();

	await fillParameters(page, richParameters, buildParameters);

	await clickWorkspaceUpdateSubmit(page, /update and start/i);

	await page.waitForSelector("text=Workspace status: Running", {
		state: "visible",
	});
};

/**
 * startAgent runs the coder agent with the provided token. It waits for the
 * agent to be ready before returning.
 */
export const startAgent = async (
	page: Page,
	token: string,
): Promise<ChildProcess> => {
	return startAgentWithCommand(page, token, coderBinary);
};

/**
 * downloadCoderVersion downloads the version provided into a temporary dir and
 * caches it so subsequent calls are fast.
 */
export const downloadCoderVersion = async (
	version: string,
): Promise<string> => {
	let versionNumber = version;
	if (versionNumber.startsWith("v")) {
		versionNumber = versionNumber.slice(1);
	}

	const binaryName = `coder-e2e-${versionNumber}`;
	const tempDir = "/tmp/coder-e2e-cache";
	// The install script adds `./bin` automatically to the path :shrug:
	const binaryPath = path.join(tempDir, "bin", binaryName);

	const exists = await new Promise<boolean>((resolve) => {
		const cp = spawn(binaryPath, ["version"]);
		cp.on("close", (code) => {
			resolve(code === 0);
		});
		cp.on("error", () => resolve(false));
	});
	if (exists) {
		return binaryPath;
	}

	// runInstallScript runs our official install script to install the binary,
	// resolving with the script's exit code.
	const runInstallScript = (): Promise<number> =>
		new Promise<number>((resolve, reject) => {
			const cp = spawn(
				path.join(__dirname, "../../install.sh"),
				[
					"--version",
					versionNumber,
					"--method",
					"standalone",
					"--prefix",
					tempDir,
					"--binary-name",
					binaryName,
				],
				{
					env: {
						...process.env,
						XDG_CACHE_HOME: "/tmp/coder-e2e-cache",
						TRACE: "1", // tells install.sh to `set -x`, helpful if something goes wrong
					},
				},
			);
			cp.stderr.on("data", (data) => console.error(data.toString()));
			cp.stdout.on("data", (data) => console.info(data.toString()));
			cp.on("error", (err) => reject(err));
			cp.on("close", (code) => resolve(code ?? 1));
		});

	// The install script downloads the release asset from GitHub, which
	// occasionally returns a transient error (e.g. HTTP 403/503, surfacing as a
	// nonzero curl exit code). Retry with exponential backoff so a single hiccup
	// does not fail the test. Partial downloads are resumed and completed
	// binaries are reused across attempts by install.sh.
	const maxAttempts = 5;
	for (let attempt = 1; attempt <= maxAttempts; attempt++) {
		const code = await runInstallScript();
		if (code === 0) {
			return binaryPath;
		}
		if (attempt === maxAttempts) {
			throw new Error(
				`install.sh failed with code ${code} after ${maxAttempts} attempts`,
			);
		}
		// Exponential backoff with jitter: ~1s, 2s, 4s, 8s between attempts.
		const backoffMs =
			2 ** (attempt - 1) * 1000 + Math.floor(Math.random() * 1000);
		console.error(
			`install.sh attempt ${attempt}/${maxAttempts} failed with code ${code}; retrying in ${backoffMs}ms`,
		);
		await new Promise((resolve) => setTimeout(resolve, backoffMs));
	}
	return binaryPath;
};

export const startAgentWithCommand = async (
	page: Page,
	token: string,
	command: string,
	...args: string[]
): Promise<ChildProcess> => {
	const cp = spawn(command, [...args, "agent", "--no-reap"], {
		env: {
			...process.env,
			CODER_AGENT_URL: `http://localhost:${coderPort}`,
			CODER_AGENT_TOKEN: token,
			CODER_AGENT_PPROF_ADDRESS: `127.0.0.1:${agentPProfPort}`,
			CODER_AGENT_PROMETHEUS_ADDRESS: `127.0.0.1:${prometheusPort}`,
		},
	});
	cp.stdout.on("data", (data: Buffer) => {
		console.info(`[agent][stdout] ${data.toString().replace(/\n$/g, "")}`);
	});
	cp.stderr.on("data", (data: Buffer) => {
		console.info(`[agent][stderr] ${data.toString().replace(/\n$/g, "")}`);
	});

	await page
		.getByTestId("agent-status-ready")
		.waitFor({ state: "visible", timeout: 15_000 });
	return cp;
};

export const stopAgent = async (cp: ChildProcess) => {
	// Wait for this agent process to exit. Agents started by parallel workers
	// share the fixed metrics port, so the port can stay open after this
	// agent is gone.
	if (cp.exitCode !== null || cp.signalCode !== null) {
		return;
	}
	const exited = once(cp, "exit");
	cp.kill();
	await exited;
};

export const waitUntilUrlIsNotResponding = async (url: string) => {
	const maxRetries = 30;
	const retryIntervalMs = 1000;
	let retries = 0;

	const axiosInstance = API.getAxiosInstance();
	while (retries < maxRetries) {
		try {
			await axiosInstance.get(url);
		} catch {
			return;
		}

		retries++;
		await new Promise((resolve) => setTimeout(resolve, retryIntervalMs));
	}
	throw new Error(
		`URL ${url} is still responding after ${maxRetries * retryIntervalMs}ms`,
	);
};

// Allows users to more easily define properties they want for agents and resources!
type RecursivePartial<T> = {
	[P in keyof T]?: T[P] extends (infer U)[]
		? RecursivePartial<U>[]
		: T[P] extends object | undefined
			? RecursivePartial<T[P]>
			: T[P];
};

type EchoProvisionerResponses = {
	init?: RecursivePartial<Response>[];
	// parse is for observing any Terraform variables
	parse?: RecursivePartial<Response>[];
	// plan occurs when the template is imported
	plan?: RecursivePartial<Response>[];
	// apply occurs when the workspace is built
	apply?: RecursivePartial<Response>[];
	graph?: RecursivePartial<Response>[];
	// extraFiles allows the bundling of terraform files in echo provisioner tars
	// in order to support dynamic parameters
	extraFiles?: Map<string, string>;
};

const emptyPlan = new TextEncoder().encode("{}");

/**
 * createTemplateVersionTar consumes a series of echo provisioner protobufs and
 * converts it into an uploadable tar file.
 */
const createTemplateVersionTar = async (
	responses: EchoProvisionerResponses = {},
): Promise<Buffer> => {
	if (responses.graph) {
		if (!responses.apply) {
			responses.apply = responses.graph.map((response) => {
				if (response.log) {
					return response;
				}
				return {
					apply: {
						error: response.graph?.error ?? "",
					},
				};
			});
		}
		if (!responses.plan) {
			responses.plan = responses.graph.map((response) => {
				if (response.log) {
					return response;
				}
				return {
					plan: {
						error: response.graph?.error ?? "",
					},
				};
			});
		}
	}

	if (!responses.init) {
		responses.init = [
			{
				init: {},
			},
		];
	}
	if (!responses.parse) {
		responses.parse = [
			{
				parse: {},
			},
		];
	}
	if (!responses.apply) {
		responses.apply = [
			{
				apply: {},
			},
		];
	}
	if (!responses.plan) {
		responses.plan = [
			{
				plan: {},
			},
		];
	}
	if (!responses.graph) {
		responses.graph = [
			{
				graph: {},
			},
		];
	}

	const tar = new TarWriter();

	if (responses.extraFiles) {
		for (const [fileName, fileContents] of responses.extraFiles) {
			tar.addFile(fileName, fileContents);
		}
	}

	responses.parse.forEach((response, index) => {
		response.parse = {
			templateVariables: [],
			error: "",
			readme: new Uint8Array(),
			workspaceTags: {},
			...response.parse,
		} as ParseComplete;
		tar.addFile(
			`${index}.parse.protobuf`,
			Response.encode(response as Response).finish(),
		);
	});
	responses.init.forEach((response, index) => {
		response.init = {
			error: "",
			timings: [],
			modules: [],
			moduleFiles: new Uint8Array(),
			moduleFilesHash: new Uint8Array(),
			...response.init,
		} as InitComplete;
		tar.addFile(
			`${index}.init.protobuf`,
			Response.encode(response as Response).finish(),
		);
	});
	responses.plan.forEach((response, index) => {
		response.plan = {
			error: "",
			timings: [],
			plan: emptyPlan,
			resourceReplacements: [],
			...response.plan,
		} as PlanComplete;
		tar.addFile(
			`${index}.plan.protobuf`,
			Response.encode(response as Response).finish(),
		);
	});

	const fillResource = (resource: RecursivePartial<Resource>) => {
		if (resource.agents) {
			resource.agents = resource.agents?.map(
				(agent: RecursivePartial<Agent>) => {
					if (agent.apps) {
						agent.apps = agent.apps.map((app) => {
							return {
								command: "",
								displayName: "example",
								external: false,
								icon: "",
								sharingLevel: AppSharingLevel.PUBLIC,
								slug: "example",
								subdomain: false,
								url: "",
								group: "",
								tooltip: "",
								...app,
							} as App;
						});
					}
					const agentResource = {
						apps: [],
						architecture: "amd64",
						connectionTimeoutSeconds: 300,
						directory: "",
						env: {},
						id: randomUUID(),
						metadata: [],
						extraEnvs: [],
						scripts: [],
						motdFile: "",
						name: "dev",
						operatingSystem: "linux",
						shutdownScript: "",
						shutdownScriptTimeoutSeconds: 0,
						startupScript: "",
						startupScriptBehavior: "",
						startupScriptTimeoutSeconds: 300,
						troubleshootingUrl: "",
						token: randomUUID(),
						devcontainers: [],
						apiKeyScope: "all",
						...agent,
					} as Agent;

					try {
						Agent.encode(agentResource);
					} catch (e) {
						let m = "Error: agentResource encode failed, missing defaults?";
						if (e instanceof Error) {
							if (!e.stack?.includes(e.message)) {
								m += `\n${e.name}: ${e.message}`;
							}
							m += `\n${e.stack}`;
						} else {
							m += `\n${e}`;
						}
						throw new Error(m);
					}

					return agentResource;
				},
			);
		}
		return {
			agents: [],
			dailyCost: 0,
			hide: false,
			icon: "",
			instanceType: "",
			metadata: [],
			name: "dev",
			type: "echo",
			modulePath: "",
			...resource,
		} as Resource;
	};

	responses.apply.forEach((response, index) => {
		response.apply = {
			error: "",
			state: new Uint8Array(),
			timings: [],
			...response.apply,
		} as ApplyComplete;

		tar.addFile(
			`${index}.apply.protobuf`,
			Response.encode(response as Response).finish(),
		);
	});
	responses.graph.forEach((response, index) => {
		response.graph = {
			error: "",
			resources: [],
			parameters: [],
			externalAuthProviders: [],
			timings: [],
			presets: [],
			resourceReplacements: [],
			...response.graph,
		} as GraphComplete;
		response.graph.resources = response.graph.resources?.map(fillResource);

		tar.addFile(
			`${index}.graph.protobuf`,
			Response.encode(response as Response).finish(),
		);
	});
	const tarFile = await tar.write();
	return Buffer.from(
		tarFile instanceof Blob ? await tarFile.arrayBuffer() : tarFile,
	);
};

export const randomName = (annotation?: string) => {
	const base = randomUUID().slice(0, 8);
	return annotation ? `${annotation}-${base}` : base;
};

/**
 * Awaiter is a helper that allows you to wait for a callback to be called. It
 * is useful for waiting for events to occur.
 */
export class Awaiter {
	private promise: Promise<void>;
	private callback?: () => void;

	constructor() {
		this.promise = new Promise((r) => {
			this.callback = r;
		});
	}

	public done(): void {
		if (this.callback) {
			this.callback();
		} else {
			this.promise = Promise.resolve();
		}
	}

	public wait(): Promise<void> {
		return this.promise;
	}
}

type MockServer = {
	app: ReturnType<typeof express>;
	/** Stops the server and drops keep-alive connections. */
	close: () => Promise<void>;
};

export const createServer = async (port: number): Promise<MockServer> => {
	await waitForPort(port); // Wait until the port is available

	const app = express();
	// We need to specify the local IP address as the web server
	// tends to fail with IPv6 related error:
	// listen EADDRINUSE: address already in use :::50516
	const server = await new Promise<Server>((resolve) => {
		const s = app.listen(port, "0.0.0.0", () => resolve(s));
	});

	return {
		app,
		close: () =>
			new Promise<void>((resolve, reject) => {
				// Order matters: stop accepting, then drop keep-alives.
				server.close((err) => (err ? reject(err) : resolve()));
				server.closeAllConnections?.();
			}),
	};
};

// The timeout stays below the 30s hook timeout so this error is reported.
async function waitForPort(
	port: number,
	host = "0.0.0.0",
	timeout = 20_000,
): Promise<void> {
	const start = Date.now();
	while (Date.now() - start < timeout) {
		const available = await isPortAvailable(port, host);
		if (available) {
			return;
		}
		console.warn(`${host}:${port} is in use, checking again in 1s`);
		await new Promise((resolve) => setTimeout(resolve, 1000)); // Wait 1 second before retrying
	}
	throw new Error(
		`Timeout: port ${port} is still in use after ${timeout / 1000} seconds.\n${describePortHolders(port)}`,
	);
}

// Best-effort list of sockets bound to the port, to show who holds it.
function describePortHolders(port: number): string {
	if (process.platform !== "linux") {
		return "";
	}
	try {
		return execFileSync("ss", ["-tanp", `( sport = :${port} )`], {
			encoding: "utf8",
			timeout: 5_000,
		});
	} catch (err) {
		return `ss failed: ${err instanceof Error ? err.message : String(err)}`;
	}
}

function isPortAvailable(port: number, host = "0.0.0.0"): Promise<boolean> {
	return new Promise((resolve, reject) => {
		const probe = net
			.createServer()
			.once("error", (err: NodeJS.ErrnoException) => {
				if (err.code === "EADDRINUSE") {
					resolve(false);
				} else {
					reject(err);
				}
			})
			.once("listening", () => {
				probe.close();
				resolve(true); // port is available
			})
			.listen(port, host);
	});
}

export const findSessionToken = async (page: Page): Promise<string> => {
	const cookies = await page.context().cookies();
	const sessionCookie = cookies.find((c) => c.name === "coder_session_token");
	if (!sessionCookie) {
		throw new Error("session token not found");
	}
	return sessionCookie.value;
};

export const echoResponsesWithParameters = (
	richParameters: RichParameter[],
): EchoProvisionerResponses => {
	let tf = `terraform {
  required_providers {
    coder = {
      source = "coder/coder"
    }
  }
}
`;

	for (const parameter of richParameters) {
		let options = "";
		if (parameter.options) {
			for (const option of parameter.options) {
				options += `
	option {
		name        = ${JSON.stringify(option.name)}
		description = ${JSON.stringify(option.description)}
		value       = ${JSON.stringify(option.value)}
		icon        = ${JSON.stringify(option.icon)}
	}
`;
			}
		}

		tf += `
data "coder_parameter" "${parameter.name}" {
	type        = ${JSON.stringify(parameter.type)}
	name        = ${JSON.stringify(parameter.displayName)}
	icon        = ${JSON.stringify(parameter.icon)}
	description = ${JSON.stringify(parameter.description)}
	mutable     = ${JSON.stringify(parameter.mutable)}`;

		if (!parameter.required) {
			tf += `
	default     = ${JSON.stringify(parameter.defaultValue)}`;
		}

		tf += `
	order       = ${JSON.stringify(parameter.order)}
	ephemeral   = ${JSON.stringify(parameter.ephemeral)}
${options}}
`;
	}

	return {
		parse: [
			{
				parse: {},
			},
		],
		init: [
			{
				init: {},
			},
		],
		plan: [
			{
				plan: {},
			},
		],
		graph: [
			{
				graph: {
					parameters: richParameters,
					resources: [
						{
							name: "example",
						},
					],
				},
			},
		],
		apply: [
			{
				apply: {},
			},
		],
		extraFiles: new Map([["main.tf", tf]]),
	};
};

export const echoResponsesWithExternalAuth = (
	providers: ExternalAuthProviderResource[],
): EchoProvisionerResponses => {
	return {
		init: [
			{
				init: {},
			},
		],
		parse: [
			{
				parse: {},
			},
		],
		graph: [
			{
				graph: {
					externalAuthProviders: providers,
					resources: [
						{
							name: "example",
						},
					],
				},
			},
		],
		apply: [
			{
				apply: {},
			},
		],
	};
};

const fillParameters = async (
	page: Page,
	richParameters: RichParameter[] = [],
	buildParameters: WorkspaceBuildParameter[] = [],
) => {
	for (const buildParameter of buildParameters) {
		const richParameter = richParameters.find(
			(richParam) => richParam.name === buildParameter.name,
		);
		if (!richParameter) {
			throw new Error(
				"build parameter is expected to be present in rich parameter schema",
			);
		}

		const parameterLabel = page.getByTestId(
			`parameter-field-${richParameter.displayName}`,
		);
		await expect(parameterLabel).toBeVisible();

		if (richParameter.options.length > 0) {
			const parameterValue = parameterLabel.getByRole("button", {
				name: buildParameter.value,
			});
			await parameterValue.click();
			continue;
		}

		switch (richParameter.type) {
			case "bool":
				{
					const parameterField = parameterLabel.locator("button");
					await parameterField.click();
				}
				break;
			case "string":
			case "number":
				{
					const parameterField = parameterLabel.locator("input");
					// Dynamic parameters can hydrate after initial render and
					// overwrite an early fill. Re-apply until the desired value
					// is stable.
					for (let attempt = 0; attempt < 3; attempt++) {
						await parameterField.fill(buildParameter.value);
						try {
							await expect(parameterField).toHaveValue(buildParameter.value, {
								timeout: 1000,
							});
							break;
						} catch (error) {
							if (attempt === 2) {
								throw error;
							}
						}
					}
				}
				break;
			default:
				// Some types like `list(string)` are not tested
				throw new Error("not implemented yet");
		}
	}
};

const clickWorkspaceUpdateSubmit = async (page: Page, name: RegExp) => {
	const submitButton = page.getByRole("button", { name });
	await expect(submitButton).toBeEnabled({ timeout: 30_000 });
	await submitButton.click();
};

export const updateTemplate = async (
	page: Page,
	organization: string,
	templateName: string,
	responses?: EchoProvisionerResponses,
) => {
	const tarball = await createTemplateVersionTar(responses);

	const sessionToken = await findSessionToken(page);
	const child = spawn(
		coderBinary,
		[
			"templates",
			"push",
			"--test.provisioner",
			"echo",
			"-y",
			"-d",
			"-",
			"-O",
			organization,
			templateName,
		],
		{
			env: {
				...process.env,
				CODER_SESSION_TOKEN: sessionToken,
				CODER_URL: `http://localhost:${coderPort}`,
			},
		},
	);

	const uploaded = new Awaiter();

	child.on("exit", (code) => {
		if (code === 0) {
			uploaded.done();
			return;
		}

		throw new Error(`coder templates push failed with code ${code}`);
	});

	child.stdin.write(tarball);
	child.stdin.end();

	await uploaded.wait();
};

export const updateTemplateSettings = async (
	page: Page,
	templateName: string,
	templateSettingValues: Pick<
		UpdateTemplateMeta,
		"name" | "display_name" | "description" | "deprecation_message"
	>,
) => {
	await page.goto(`/templates/${templateName}/settings`, {
		waitUntil: "domcontentloaded",
	});

	for (const [key, value] of Object.entries(templateSettingValues)) {
		// Skip max_port_share_level for now since the frontend is not yet able to handle it
		if (key === "max_port_share_level") {
			continue;
		}
		const labelText = capitalize(key).replace("_", " ");
		await page.getByLabel(labelText, { exact: true }).fill(value);
	}

	await page.getByRole("button", { name: /save/i }).click();

	const name = templateSettingValues.name ?? templateName;
	await expectUrl(page).toHavePathNameEndingWith(`/${name}/docs`);
};

export const updateWorkspace = async (
	page: Page,
	workspaceName: string,
	workspaceStatus: WorkspaceStatus,
	richParameters: RichParameter[] = [],
	buildParameters: WorkspaceBuildParameter[] = [],
) => {
	const user = currentUser(page);
	await page.goto(`/@${user.username}/${workspaceName}`, {
		waitUntil: "domcontentloaded",
	});

	await page.getByTestId("workspace-update-button").click();
	await page.getByTestId("confirm-button").click();

	await page.getByRole("link", { name: /go to workspace parameters/i }).click();

	await fillParameters(page, richParameters, buildParameters);

	if (workspaceStatus === "running") {
		await clickWorkspaceUpdateSubmit(page, /update and restart/i);
		// Confirmation dialog.
		await page.getByRole("button", { name: /restart/i }).click();
	} else {
		await clickWorkspaceUpdateSubmit(page, /update and start/i);
	}
};

export const updateWorkspaceParameters = async (
	page: Page,
	workspaceName: string,
	workspaceStatus: WorkspaceStatus,
	richParameters: RichParameter[] = [],
	buildParameters: WorkspaceBuildParameter[] = [],
) => {
	const user = currentUser(page);
	await page.goto(`/@${user.username}/${workspaceName}/settings/parameters`, {
		waitUntil: "domcontentloaded",
	});

	await fillParameters(page, richParameters, buildParameters);

	if (workspaceStatus === "running") {
		await clickWorkspaceUpdateSubmit(page, /update and restart/i);
		// Confirmation dialog.
		await page.getByRole("button", { name: /restart/i }).click();
	} else {
		await clickWorkspaceUpdateSubmit(page, /update and start/i);
	}

	await page.waitForSelector("text=Workspace status: Running", {
		state: "visible",
	});
};

export async function openTerminalWindow(
	page: Page,
	context: BrowserContext,
	workspaceName: string,
	agentName = "dev",
): Promise<Page> {
	// Wait for the web terminal to open in a new tab
	const pagePromise = context.waitForEvent("page");
	await page
		.getByRole("link", { name: /terminal/i })
		.click({ timeout: 60_000 });
	const terminal = await pagePromise;
	await terminal.waitForLoadState("domcontentloaded");

	// Specify that the shell should be `bash`, to prevent inheriting a shell that
	// isn't POSIX compatible, such as Fish.
	const user = currentUser(page);
	const commandQuery = `?command=${encodeURIComponent("/usr/bin/env bash")}`;
	await expectUrl(terminal).toHavePathName(
		`/@${user.username}/${workspaceName}.${agentName}/terminal`,
	);
	await terminal.goto(
		`/@${user.username}/${workspaceName}.${agentName}/terminal${commandQuery}`,
	);

	// The terminal command confirmation dialog requires explicit user
	// approval before the command executes.
	await terminal.getByRole("button", { name: "Run command" }).click();

	return terminal;
}

type UserValues = {
	name: string;
	username: string;
	email: string;
	password: string;
	roles: string[];
};

export async function createUser(
	page: Page,
	userValues: Partial<UserValues> = {},
	orgName = defaultOrganizationName,
): Promise<UserValues> {
	const returnTo = page.url();

	await page.goto("/deployment/users", { waitUntil: "domcontentloaded" });
	await expect(page).toHaveTitle("Users - Coder");

	await page.getByRole("link", { name: "New user" }).click();
	await expect(page).toHaveTitle("New user - Coder");

	const username = userValues.username ?? randomName();
	const name = userValues.name ?? username;
	const email = userValues.email ?? `${username}@coder.com`;
	const password = userValues.password || defaultPassword;
	const roles = userValues.roles ?? [];

	await page.getByLabel("Username").fill(username);
	if (name) {
		await page.getByLabel("Name", { exact: true }).fill(name);
	}
	await page.getByLabel("Email").fill(email);

	// If the organization picker is present on the page, select the default
	// organization.
	const orgPicker = page.getByLabel("Organization *");
	const organizationsEnabled = await orgPicker.isVisible();
	if (organizationsEnabled) {
		// The organization picker will be disabled if there is only one option.
		const pickerIsDisabled = await orgPicker.isDisabled();
		if (!pickerIsDisabled) {
			await orgPicker.click();
			await page.getByText(orgName, { exact: true }).click();
		}
	}

	await page.getByLabel("Login Type").click();
	await page.getByRole("option", { name: "Password", exact: false }).click();
	// Using input[name=password] due to the select element utilizing 'password'
	// as the label for the currently active option.
	const passwordField = page.locator("input[name=password]");
	await passwordField.fill(password);
	await page.getByRole("button", { name: /save/i }).click();
	await expect(page.getByText(/created successfully/)).toBeVisible();

	await expect(page).toHaveTitle("Users - Coder");
	const addedRow = page.locator("tr", { hasText: email });
	await expect(addedRow).toBeVisible();

	// Give them a role
	await addedRow.getByLabel("Open menu").click();
	await page.getByText("Edit roles").click();
	for (const role of roles) {
		await page.getByRole("dialog").getByText(role, { exact: true }).click();
	}
	await page.getByText("Confirm").click();

	await page.goto(returnTo, { waitUntil: "domcontentloaded" });
	return { name, username, email, password, roles };
}

export async function createOrganization(page: Page): Promise<{
	name: string;
	displayName: string;
	description: string;
}> {
	// Create a new organization to test
	await page.goto("/organizations/new", { waitUntil: "domcontentloaded" });
	const name = randomName();
	await page.getByLabel("Slug").fill(name);
	const displayName = `Org ${name}`;
	await page.getByLabel("Display name").fill(displayName);
	const description = `Org description ${name}`;
	await page.getByLabel("Description").fill(description);
	await page.getByLabel("Icon", { exact: true }).fill("/emojis/1f957.png");
	await page.getByRole("button", { name: /create organization/i }).click();

	await expectUrl(page).toHavePathName(`/organizations/${name}`);
	await expect(page.getByText(/created successfully/)).toBeVisible();

	return { name, displayName, description };
}

/**
 * @param organization organization name
 * @param user user email or username
 */
export async function addUserToOrganization(
	page: Page,
	organization: string,
	user: string,
	roles: string[] = [],
): Promise<void> {
	await page.goto(`/organizations/${organization}`, {
		waitUntil: "domcontentloaded",
	});

	await page.getByPlaceholder("User email or username").fill(user);
	await page.getByRole("option", { name: user }).click();
	await page.getByRole("button", { name: "Add user" }).click();
	const addedRow = page.locator("tr", { hasText: user });
	await expect(addedRow).toBeVisible();

	await addedRow.getByLabel("Edit user roles").click();
	for (const role of roles) {
		await page.getByText(role).click();
	}
	await page.mouse.click(10, 10); // close the popover by clicking outside of it
}
