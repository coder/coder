import type { ExternalAuth } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { SignInLayout } from "#/components/SignInLayout/SignInLayout";
import { Welcome } from "#/components/Welcome/Welcome";

type AccountExternalAuthPageViewProps = {
	username: string;
	externalAuth: ExternalAuth;
	error: unknown;
	headingRef: React.Ref<HTMLHeadingElement>;
	unlinkButtonRef: React.Ref<HTMLButtonElement>;
	onUnlink: () => void;
};

export const AccountExternalAuthPageView: React.FC<
	AccountExternalAuthPageViewProps
> = ({
	username,
	externalAuth,
	error,
	headingRef,
	unlinkButtonRef,
	onUnlink,
}) => {
	const providerName = externalAuth.display_name;

	return (
		<SignInLayout>
			{Boolean(error) && <ErrorAlert error={error} className="mb-6" />}
			{externalAuth.authenticated ? (
				<>
					<Welcome headingRef={headingRef}>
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
					<Welcome headingRef={headingRef}>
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
