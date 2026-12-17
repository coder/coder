import { useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { useParams } from "react-router";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import {
	unlinkUserExternalAuth,
	userExternalAuthProvider,
} from "#/api/queries/externalAuth";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { DeleteDialog } from "#/components/Dialog/DeleteDialog/DeleteDialog";
import { Loader } from "#/components/Loader/Loader";
import { SignInLayout } from "#/components/SignInLayout/SignInLayout";
import { toast } from "#/components/Toaster/toast";
import { AccountExternalAuthPageView } from "./AccountExternalAuthPageView";

const AccountExternalAuthPage: React.FC = () => {
	const { provider = "", user: username = "" } = useParams();
	const queryClient = useQueryClient();
	const linkQuery = useQuery(userExternalAuthProvider(username, provider));
	const unlinkMutation = useMutation(
		unlinkUserExternalAuth(queryClient, username, provider),
	);
	const [isConfirmingUnlink, setIsConfirmingUnlink] = useState(false);
	const headingRef = useRef<HTMLHeadingElement>(null);
	const unlinkButtonRef = useRef<HTMLButtonElement>(null);

	if (linkQuery.data === undefined) {
		if (linkQuery.error) {
			return (
				<SignInLayout>
					<ErrorAlert error={linkQuery.error} />
				</SignInLayout>
			);
		}
		return <Loader />;
	}

	return (
		<>
			<AccountExternalAuthPageView
				username={username}
				externalAuth={linkQuery.data}
				error={linkQuery.error}
				headingRef={headingRef}
				unlinkButtonRef={unlinkButtonRef}
				onUnlink={() => setIsConfirmingUnlink(true)}
			/>
			<DeleteDialog
				isOpen={isConfirmingUnlink}
				title="Unlink application"
				verb="Unlinking"
				entity="application"
				label="Name of the application to unlink"
				confirmText="Unlink"
				info={
					linkQuery.data.supports_revocation
						? `Coder removes the link of ${username} and tries to revoke its token at the provider. A provider that revokes every token of the provider account also disconnects the other Coder users who use that account.`
						: `Coder removes the link of ${username} but does not revoke its token. To revoke the token, do so at the provider.`
				}
				name={provider}
				confirmLoading={unlinkMutation.isPending}
				onCancel={() => setIsConfirmingUnlink(false)}
				// Radix returns focus to its trigger on close, and this dialog has
				// none, so focus would land on <body>. A successful unlink removes
				// the button, so focus then goes to the heading with the result.
				onCloseAutoFocus={(event) => {
					event.preventDefault();
					(unlinkButtonRef.current ?? headingRef.current)?.focus();
				}}
				onConfirm={() => {
					unlinkMutation.mutate(undefined, {
						onSuccess: (resp) => {
							setIsConfirmingUnlink(false);
							toast.success(
								resp.token_revoked
									? `Unlinked ${username} and revoked the token at the provider.`
									: `Unlinked ${username}. The token was not revoked at the provider.`,
							);
						},
						onError: (error) => {
							toast.error(
								getErrorMessage(error, "Error unlinking application."),
								{
									description: getErrorDetail(error),
								},
							);
						},
					});
				}}
			/>
		</>
	);
};

export default AccountExternalAuthPage;
