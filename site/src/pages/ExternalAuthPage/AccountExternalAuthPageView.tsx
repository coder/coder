import type { ExternalAuth } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { SignInLayout } from "#/components/SignInLayout/SignInLayout";
import { Welcome } from "#/components/Welcome/Welcome";

type AccountExternalAuthPageViewProps = {
	username: string;
	externalAuth: ExternalAuth;
	error: unknown;
	unlinkButtonRef: React.Ref<HTMLButtonElement>;
	onUnlink: () => void;
};

export const AccountExternalAuthPageView: React.FC<
	AccountExternalAuthPageViewProps
> = ({ username, externalAuth, error, unlinkButtonRef, onUnlink }) => {
	const providerName = externalAuth.display_name;

	return (
		<SignInLayout>
			{Boolean(error) && <ErrorAlert error={error} className="mb-6" />}
			{externalAuth.authenticated ? (
				<>
					<Welcome>
						{username} is connected to {providerName}
					</Welcome>
					<p className="m-0 pt-4 text-center text-base leading-relaxed text-content-secondary">
						{externalAuth.user?.login ? (
							<>
								The link uses the {providerName} account{" "}
								<strong className="text-content-primary">
									@{externalAuth.user.login}
								</strong>
								.
							</>
						) : (
							`Coder cannot show which ${providerName} account the link uses. Check the account at ${providerName}.`
						)}
					</p>
					<p className="m-0 pt-2 text-center text-base leading-relaxed text-content-secondary">
						If {username} must use another account, unlink this one, log in to{" "}
						{providerName} as the other account, and connect again.
					</p>
					<Button
						ref={unlinkButtonRef}
						variant="outline"
						className="mt-6"
						onClick={onUnlink}
					>
						Unlink
					</Button>
				</>
			) : (
				<>
					<Welcome>
						{username} is not connected to {providerName}
					</Welcome>
					<p className="m-0 pt-4 text-center text-base leading-relaxed text-content-secondary">
						Coder found no valid {providerName} link for {username}.
					</p>
				</>
			)}
		</SignInLayout>
	);
};
