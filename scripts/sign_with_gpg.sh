#!/usr/bin/env bash

# This script signs a given file with the release GPG key, which is held in
# Google Cloud KMS (see scripts/gpgkms).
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

# Fingerprint of the release signing key. scripts/gpgkms derives it from the
# KMS key and its pinned identity.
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

gpgkms_bin="$gnupg_home_temp/gpgkms"
(cd "$PROJECT_ROOT" && go build -o "$gpgkms_bin" ./scripts/gpgkms)
gpgkms() {
	GOOGLE_APPLICATION_CREDENTIALS="$CODER_GPG_KMS_CREDENTIALS_FILE" "$gpgkms_bin" "$@"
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

gpgkms public-key -key "$CODER_GPG_KMS_KEY" | gpg --homedir "$gnupg_home_temp" --batch --import 1>&2

# Fail before anything is signed when the key derived from KMS is not the
# release key. The derived key has no subkeys, so the keyring must hold exactly
# one fingerprint.
imported_fingerprints="$(gpg --homedir "$gnupg_home_temp" --batch --with-colons --fingerprint | awk -F: '/^fpr/ { print $10 }')"
if [[ "$imported_fingerprints" != "$RELEASE_KEY_FINGERPRINT" ]]; then
	error "KMS key fingerprint is ${imported_fingerprints:-missing}, expected $RELEASE_KEY_FINGERPRINT"
fi

signature="$gnupg_home_temp/signature.v2.asc"
gpgkms sign -key "$CODER_GPG_KMS_KEY" -out "$signature" "$FILE_TO_SIGN" 1>&2
assert_signer "$signature"

# Install the signature only after it has been verified.
mv "$signature" "${FILE_TO_SIGN}.v2.asc"

echo "${FILE_TO_SIGN}.v2.asc"
