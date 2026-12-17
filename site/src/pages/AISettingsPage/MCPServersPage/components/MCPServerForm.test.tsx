import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { API } from "#/api/api";
import type { UpdateMCPServerConfigRequest } from "#/api/typesGenerated";
import {
	MockDefaultOrganization,
	MockMCPServerConfigACL,
	MockMCPServerConfigACLAvailable,
} from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { MockCoderMCPServer } from "../testFixtures";
import { MCPServerForm } from "./MCPServerForm";

it.each([true, false])(
	"keeps server details read-only with sharing permission %s",
	async (canShareServer) => {
		const getACL = vi
			.spyOn(API.experimental, "getMCPServerConfigACL")
			.mockResolvedValue(MockMCPServerConfigACL);
		const available = vi
			.spyOn(API.experimental, "getMCPServerConfigACLAvailable")
			.mockResolvedValue(MockMCPServerConfigACLAvailable);
		try {
			const user = userEvent.setup();
			render(
				<MCPServerForm
					server={MockCoderMCPServer}
					organization={MockDefaultOrganization}
					listPath="/servers"
					isSaving={false}
					isDeleting={false}
					canSelectUserOIDC={false}
					canShareServer={canShareServer}
					onCancel={vi.fn()}
				/>,
			);
			const displayName = screen.getByLabelText(/display name/i);
			await user.type(displayName, " v2");
			expect(displayName).toHaveValue(MockCoderMCPServer.display_name);
			expect(getACL).not.toHaveBeenCalled();

			if (canShareServer) {
				await user.click(
					screen.getByRole("button", { name: "Manage permissions" }),
				);
				await waitFor(() =>
					expect(getACL).toHaveBeenCalledExactlyOnceWith(
						MockCoderMCPServer.organization_id,
						MockCoderMCPServer.id,
					),
				);
			} else {
				expect(
					screen.queryByRole("button", { name: "Manage permissions" }),
				).toBeNull();
			}
		} finally {
			getACL.mockRestore();
			available.mockRestore();
		}
	},
);

it.each(["", "replacement-signing-secret"])(
	"saves only a nonempty replacement signing secret: %s",
	async (secret) => {
		const user = userEvent.setup();
		const onUpdateServer = vi.fn(async () => undefined);
		render(
			<MCPServerForm
				server={MockCoderMCPServer}
				listPath="/servers"
				isSaving={false}
				isDeleting={false}
				canSelectUserOIDC
				onUpdateServer={onUpdateServer}
				onCancel={vi.fn()}
			/>,
		);
		await user.type(screen.getByLabelText(/display name/i), " Updated");
		await user.click(screen.getByRole("button", { name: /behavior/i }));
		const input = screen.getByLabelText("Signing secret");
		await user.click(input);
		if (secret) await user.type(input, secret);
		await user.click(screen.getByRole("button", { name: "Update server" }));
		await waitFor(() => {
			expect(onUpdateServer).toHaveBeenCalledWith(
				MockCoderMCPServer.id,
				expect.objectContaining({ signing_secret: secret || undefined }),
			);
		});
	},
);

const renderCreateAPIKeyForm = async () => {
	const user = userEvent.setup();
	const onCreateServer = vi.fn(async () => undefined);
	render(
		<MCPServerForm
			isSaving={false}
			canSelectUserOIDC
			onCreateServer={onCreateServer}
		/>,
	);
	await user.type(screen.getByLabelText(/display name/i), "GitHub");
	await user.type(
		screen.getByLabelText(/server url/i),
		"https://api.githubcopilot.com/mcp/",
	);
	await user.click(screen.getByRole("button", { name: /authentication/i }));
	await user.click(
		screen.getByRole("combobox", { name: /authentication method/i }),
	);
	await user.click(screen.getByRole("option", { name: "API key" }));
	return {
		user,
		onCreateServer,
		addServer: screen.getByRole("button", { name: "Add server" }),
		headerName: screen.getByLabelText(/header name/i),
		headerValue: screen.getByLabelText(/header value/i),
	};
};

it("creates an API key server only once a header value is entered", async () => {
	const { user, onCreateServer, addServer, headerValue } =
		await renderCreateAPIKeyForm();

	await user.click(addServer);
	// Clearing a typed value and leaving the field restores the masked
	// placeholder even though no key is saved.
	await user.type(headerValue, "x");
	await user.clear(headerValue);
	await user.tab();
	await user.click(addServer);
	expect(onCreateServer).not.toHaveBeenCalled();

	await user.type(headerValue, "Bearer x");
	await user.click(addServer);
	await waitFor(() => {
		expect(onCreateServer).toHaveBeenCalledWith(
			expect.objectContaining({
				auth_type: "api_key",
				api_key_header: "Authorization",
				api_key_value: "Bearer x",
			}),
		);
	});
});

it("does not create an API key server without a header name", async () => {
	const { user, onCreateServer, addServer, headerName, headerValue } =
		await renderCreateAPIKeyForm();

	await user.type(headerValue, "Bearer x");
	await user.clear(headerName);
	await user.type(headerName, " ");
	await user.click(addServer);
	expect(onCreateServer).not.toHaveBeenCalled();
});

it("updates an API key server without re-entering the saved key", async () => {
	const user = userEvent.setup();
	const onUpdateServer = vi.fn(async () => undefined);
	const server = {
		...MockCoderMCPServer,
		auth_type: "api_key",
		api_key_header: "X-API-Key",
		has_api_key: true,
	};
	render(
		<MCPServerForm
			server={server}
			listPath="/servers"
			isSaving={false}
			isDeleting={false}
			canSelectUserOIDC
			onUpdateServer={onUpdateServer}
			onCancel={vi.fn()}
		/>,
	);
	await user.type(screen.getByLabelText(/display name/i), " Updated");
	await user.click(screen.getByRole("button", { name: "Update server" }));
	await waitFor(() => {
		expect(onUpdateServer).toHaveBeenCalledWith(
			server.id,
			expect.objectContaining({
				api_key_header: "X-API-Key",
				api_key_value: undefined,
			}),
		);
	});
});

it("clears a stored OAuth2 resource URL on update", async () => {
	const user = userEvent.setup();
	const onUpdateServer = vi.fn(async () => undefined);
	const mockOAuth2Server = {
		...MockCoderMCPServer,
		oauth2_resource: "https://mcp.example.com/mcp",
	};
	render(
		<MCPServerForm
			server={mockOAuth2Server}
			listPath="/servers"
			isSaving={false}
			isDeleting={false}
			canSelectUserOIDC
			onUpdateServer={onUpdateServer}
			onCancel={vi.fn()}
		/>,
	);
	await user.click(screen.getByRole("button", { name: /authentication/i }));
	await user.clear(screen.getByLabelText("Resource URL"));
	await user.click(screen.getByRole("button", { name: "Update server" }));
	await waitFor(() => {
		expect(onUpdateServer).toHaveBeenCalledWith(
			mockOAuth2Server.id,
			expect.objectContaining({ oauth2_resource: "" }),
		);
	});
});

it("registers an OAuth2 client automatically when a server switches to OAuth2", async () => {
	const user = userEvent.setup();
	const onUpdateServer = vi.fn(
		async (_id: string, _req: UpdateMCPServerConfigRequest) => undefined,
	);
	const mockNoAuthServer = { ...MockCoderMCPServer, auth_type: "none" };
	render(
		<MCPServerForm
			server={mockNoAuthServer}
			listPath="/servers"
			isSaving={false}
			isDeleting={false}
			canSelectUserOIDC
			onUpdateServer={onUpdateServer}
			onCancel={vi.fn()}
		/>,
	);
	await user.click(screen.getByRole("button", { name: /authentication/i }));
	await user.click(
		screen.getByRole("combobox", { name: /authentication method/i }),
	);
	await user.click(screen.getByRole("option", { name: "OAuth2" }));
	await user.click(screen.getByRole("button", { name: "Update server" }));
	await waitFor(() => {
		expect(onUpdateServer).toHaveBeenCalledWith(
			mockNoAuthServer.id,
			expect.objectContaining({
				auth_type: "oauth2",
				oauth2_client_registration: "dynamic",
			}),
		);
	});
	expect(onUpdateServer.mock.calls[0]?.[1]).not.toHaveProperty(
		"oauth2_client_id",
	);
});
