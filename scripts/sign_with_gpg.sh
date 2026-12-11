#!/usr/bin/env bash

# This script signs a given file with the release GPG key, which is held in
# Google Cloud KMS (see scripts/gpgkms.sh).
# It expects the file to be signed as the first argument.
#
# Usage: ./sign_with_gpg.sh path/to/binary
#
# On success, the detached signature is written next to the input file as
# <file>.v2.asc, and its path is printed. For slim binaries, the Makefile
# copies it to /site/out/bin/.
#
# Depends on the GPG utility. Requires the following environment variables to be set:
#  - $CODER_GPG_KMS_KEY: The Cloud KMS CryptoKeyVersion resource name.
#  - $CODER_GPG_KMS_CREDENTIALS_FILE: Google credentials for the KMS signer.
#    Only gpgkms sees them, so they don't replace the job's default credentials.

set -euo pipefail
# shellcheck source=scripts/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

# Fingerprint of the release signing key. Must match the -fingerprint flag in
# scripts/gpgkms.sh.
readonly RELEASE_KEY_FINGERPRINT="0F685EFE0AE5A8182A473DD86E3A8E5613707520"

requiredenvs CODER_GPG_KMS_KEY CODER_GPG_KMS_CREDENTIALS_FILE

FILE_TO_SIGN="${1:-}"

if [[ -z "$FILE_TO_SIGN" ]]; then
	error "Usage: $0 <file_to_sign>"
fi

if [[ ! -f "$FILE_TO_SIGN" ]]; then
	error "File not found: $FILE_TO_SIGN"
fi

# Never leave a signature from an earlier build next to a newly built file.
rm -f "${FILE_TO_SIGN}.v2.asc"

gnupg_home_temp="$(mktemp -d)"
trap 'rm -rf "$gnupg_home_temp"' EXIT

gpgkms() {
	GOOGLE_APPLICATION_CREDENTIALS="$CODER_GPG_KMS_CREDENTIALS_FILE" "$PROJECT_ROOT/scripts/gpgkms.sh" "$@"
}

# assert_signer fails unless the given detached signature for FILE_TO_SIGN holds
# exactly one valid signature, made by the release signing key. The keyring
# holds only that key, so a signature from any other key cannot verify.
assert_signer() {
	local signature="$1"
	local status
	if ! status="$(gpg --homedir "$gnupg_home_temp" --batch --status-fd 1 --verify "$signature" "$FILE_TO_SIGN" 2>/dev/null)"; then
		error "Signature verification failed: $signature"
	fi

	local -a valid=()
	local line
	while IFS= read -r line; do
		if [[ "$line" == "[GNUPG:] VALIDSIG "* ]]; then
			valid+=("$line")
		fi
	done <<<"$status"
	if [[ ${#valid[@]} -ne 1 ]]; then
		error "Expected exactly one valid signature in $signature, found ${#valid[@]}"
	fi

	# VALIDSIG fields: the signing key fingerprint is the first, the primary
	# key fingerprint the last.
	local -a fields
	read -r -a fields <<<"${valid[0]}"
	local signing_fingerprint="${fields[2]}"
	local primary_fingerprint="${fields[${#fields[@]} - 1]}"
	if [[ "$signing_fingerprint" != "$RELEASE_KEY_FINGERPRINT" || "$primary_fingerprint" != "$RELEASE_KEY_FINGERPRINT" ]]; then
		error "Signature $signature was made by $signing_fingerprint, expected $RELEASE_KEY_FINGERPRINT"
	fi
}

# -fingerprint makes gpgkms itself fail when the key it derives doesn't match,
# before anything is signed. scripts/gpgkms.sh passes its own copy as well; the
# one given here comes later on the command line, so it is the one that applies.
gpgkms public-key -key "$CODER_GPG_KMS_KEY" -fingerprint "$RELEASE_KEY_FINGERPRINT" | gpg --homedir "$gnupg_home_temp" --batch --import 1>&2

signature="$gnupg_home_temp/signature.v2.asc"
gpgkms sign -key "$CODER_GPG_KMS_KEY" -fingerprint "$RELEASE_KEY_FINGERPRINT" -out "$signature" "$FILE_TO_SIGN" 1>&2
assert_signer "$signature"

# Install the signature only after it has been verified.
mv "$signature" "${FILE_TO_SIGN}.v2.asc"

echo "${FILE_TO_SIGN}.v2.asc"
