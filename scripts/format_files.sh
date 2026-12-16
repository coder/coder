#!/usr/bin/env bash
# Format repository files in batches. --hook also checks shell scripts.
set -euo pipefail

if [[ $# -lt 2 ]]; then
	echo "usage: $0 --hook|--go|--biome|--shell|--terraform|--markdown <file>..." >&2
	exit 2
fi

mode=$1
shift
case "$mode" in
--hook | --go | --biome | --shell | --terraform | --markdown) ;;
*)
	echo "unknown format mode: $mode" >&2
	exit 2
	;;
esac

go_files=()
biome_files=()
shell_files=()
terraform_files=()
markdown_files=()

for file in "$@"; do
	# Prefix relative paths beginning with a dash so formatters do not parse them as flags.
	if [[ $file == -* ]]; then
		file="./$file"
	fi
	[[ -f $file ]] || continue
	kind=
	case "$file" in
	*.go) kind=go ;;
	site/*.ts | site/*.tsx | site/*.js | site/*.jsx) kind=biome ;;
	*.sh | scripts/githooks/*) kind=shell ;;
	*.tf | *.tfvars) kind=terraform ;;
	*.md) kind=markdown ;;
	*.ts | *.tsx | *.js | *.jsx)
		if [[ $mode != --hook ]]; then
			kind=biome
		fi
		;;
	esac
	if [[ $mode != --hook && $mode != "--$kind" ]]; then
		continue
	fi
	case "$kind" in
	go)
		if ! grep -q '^// Code generated .* DO NOT EDIT\.$' "$file"; then
			go_files+=("$file")
		fi
		;;
	biome) biome_files+=("$file") ;;
	shell) shell_files+=("$file") ;;
	terraform) terraform_files+=("$file") ;;
	markdown) markdown_files+=("$file") ;;
	esac
done

if [[ ${#go_files[@]} -gt 0 ]]; then
	./scripts/format_go_file.sh "${go_files[@]}"
fi
if [[ ${#biome_files[@]} -gt 0 ]]; then
	make -s site/node_modules/.installed
	paths=()
	for file in "${biome_files[@]}"; do
		if [[ $file == /* ]]; then
			paths+=("$file")
		else
			paths+=("../$file")
		fi
	done
	(cd site && pnpm exec biome format --no-errors-on-unmatched --write "${paths[@]}")
fi
if [[ ${#shell_files[@]} -gt 0 ]]; then
	shfmt -w "${shell_files[@]}"
	if [[ $mode == --hook ]]; then
		shellcheck --external-sources "${shell_files[@]}"
	fi
fi
if [[ ${#terraform_files[@]} -gt 0 ]]; then
	terraform fmt "${terraform_files[@]}"
fi
if [[ ${#markdown_files[@]} -gt 0 ]]; then
	make -s node_modules/.installed
	pnpm exec markdown-table-formatter "${markdown_files[@]}"
	# sember formats only docs/. .sember.toml excludes the generated pages.
	root=$(pwd -P)
	sember_files=()
	for file in "${markdown_files[@]}"; do
		abs=$(realpath "$file")
		case "${abs#"$root"/}" in
		docs/*) sember_files+=("$file") ;;
		esac
	done
	if [[ ${#sember_files[@]} -gt 0 ]]; then
		mise exec "github:nickvigilante/sember" -- sember "${sember_files[@]}"
	fi
fi
