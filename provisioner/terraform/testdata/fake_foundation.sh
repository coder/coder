#!/usr/bin/env sh

# A stand-in for Terraform in the tests of a foundation session.

VERSION=$1
MODE=$2
# In the mode "wait" the path of the file that lets the command go on, and in
# the mode "planfile" the size of the plan file in bytes.
ARG=$3
shift 3

# In the mode "showfails" a plan succeeds, and one `terraform show` of its
# plan file fails with more output than the error of a build holds: the one
# with -json when the argument is "json", the other when it is "rendering".
if [ "$MODE" = showfails ]; then
	case "$1" in
	plan)
		for arg in "$@"; do
			case "$arg" in
			-out=*) echo plan >"${arg#-out=}" ;;
			esac
		done
		exit 0
		;;
	show)
		show=rendering
		if [ "$2" = -json ]; then
			show=json
		fi
		if [ "$show" = "$ARG" ]; then
			# The first 4 KiB end inside a character of two bytes.
			{
				head -c 4095 /dev/zero | tr '\0' x
				printf '\303\251'
				head -c 4095 /dev/zero | tr '\0' x
			} >&2
			exit 1
		fi
		;;
	esac
fi

json_print() {
	echo "{\"@level\":\"error\",\"@message\":\"$*\"}"
}

case "$1" in
version)
	cat <<-EOF
		{
			"terraform_version": "${VERSION}",
			"platform": "linux_amd64",
			"provider_selections": {},
			"terraform_outdated": false
		}
	EOF
	exit 0
	;;
init)
	exit 0
	;;
plan)
	case "$MODE" in
	wait)
		# Like Terraform, keep running after an interrupt.
		trap 'json_print interrupt' INT

		json_print plan_start
		while [ ! -e "$ARG" ]; do
			sleep 0.1
		done
		json_print plan_end
		exit 1
		;;
	planfile)
		for arg in "$@"; do
			case "$arg" in
			-out=*) out=${arg#-out=} ;;
			esac
		done
		head -c "$ARG" /dev/zero >"$out"
		exit 0
		;;
	esac
	;;
show)
	case "$2" in
	-json) echo '{"format_version":"1.2"}' ;;
	*) echo "rendered" ;;
	esac
	exit 0
	;;
esac

exit 10
