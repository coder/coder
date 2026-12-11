#!/usr/bin/env sh

# A stand-in for Terraform in the tests of a foundation session.

VERSION=$1
MODE=$2
# In the modes "wait" and "initwait" the path of the file that lets the
# command go on, in the modes "planfile" and "statefile" the size of that
# file in bytes, and in the mode "foundationfile" the directory that gets a
# copy of the foundation file.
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

# record_foundation_file copies the foundation file the step was given, and
# writes the path it was given and its CODER_ variables beside the copy.
record_foundation_file() {
	printf '%s' "$CODER_FOUNDATION_FILE" >"$ARG/$1.path"
	cp "$CODER_FOUNDATION_FILE" "$ARG/$1.json"
	env | grep '^CODER_' >"$ARG/$1.env"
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
	case "$MODE" in
	initwait)
		# Like Terraform, keep running after an interrupt.
		trap 'json_print interrupt' INT

		json_print init_start
		while [ ! -e "$ARG" ]; do
			sleep 0.1
		done
		json_print init_end
		;;
	esac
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
	applyargs)
		for arg in "$@"; do
			case "$arg" in
			-out=*) echo plan >"${arg#-out=}" ;;
			esac
		done
		exit 0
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
	foundationfile)
		record_foundation_file plan
		for arg in "$@"; do
			case "$arg" in
			-out=*) out=${arg#-out=} ;;
			esac
		done
		echo plan >"$out"
		exit 0
		;;
	esac
	;;
show)
	case "$2" in
	-json) echo '{"format_version":"1.2","planned_values":{"root_module":{}}}' ;;
	*) echo "rendered" ;;
	esac
	exit 0
	;;
apply)
	case "$MODE" in
	wait)
		# Like Terraform, keep running after an interrupt.
		trap 'json_print interrupt' INT

		echo '{"version": 4, "serial": 1}' >terraform.tfstate
		json_print apply_start
		while [ ! -e "$ARG" ]; do
			sleep 0.1
		done
		json_print apply_end
		exit 0
		;;
	outputfails)
		echo '{"version": 4, "serial": 1}' >terraform.tfstate
		exit 0
		;;
	applyargs)
		# The apply logs its arguments.
		json_print "apply arguments: $*"
		echo '{"version": 4, "serial": 1}' >terraform.tfstate
		exit 0
		;;
	statefifo)
		# The apply ends well and leaves a FIFO where the state file is.
		mkfifo terraform.tfstate
		exit 0
		;;
	statelink)
		# The apply ends well and leaves a link where the state file is.
		# The argument is the file that the link names.
		ln -s "$ARG" terraform.tfstate
		exit 0
		;;
	statecutexit)
		# The apply cuts the state file, and ends by itself when it is
		# stopped and let run on. The argument is what it writes to the
		# file after the cut.
		printf '%s' "$ARG" >terraform.tfstate
		trap 'exit 1' CONT
		json_print cut
		while :; do
			sleep 0.01
		done
		;;
	statelock)
		# Like Terraform, create the state file with no bytes when the
		# state is locked, and write it only when the first resource is
		# done. The argument is the seconds that the resource takes.
		locked=true
		for arg in "$@"; do
			if [ "$arg" = -lock=false ]; then
				locked=false
			fi
		done
		if $locked; then
			: >terraform.tfstate
		fi
		json_print first_resource
		sleep "$ARG"
		echo '{"version": 4, "serial": 1}' >terraform.tfstate
		exit 0
		;;
	statecut)
		# Like Terraform, write the state file in place, again and again:
		# cut it to no bytes, write a part of it, and write all of it. The
		# argument is the seconds that each of the first two steps takes.
		serial=0
		while :; do
			serial=$((serial + 1))
			: >terraform.tfstate
			json_print "cut $serial"
			sleep "$ARG"
			printf '{"version": 4, "outputs": {}' >terraform.tfstate
			json_print "partial $serial"
			sleep "$ARG"
			echo "{\"version\": 4, \"serial\": $serial}" >terraform.tfstate
			json_print "written $serial"
			sleep 0.2
		done
		;;
	statedirectory)
		# The apply fails and leaves a state that cannot be read.
		mkdir terraform.tfstate
		exit 1
		;;
	statefile)
		head -c "$ARG" /dev/zero >terraform.tfstate
		exit 0
		;;
	foundationfile)
		record_foundation_file apply
		echo '{"version": 4, "serial": 1}' >terraform.tfstate
		exit 0
		;;
	esac
	;;
output)
	# In the mode "outputfails" an apply succeeds and its outputs cannot be
	# read.
	if [ "$MODE" = outputfails ]; then
		echo "the outputs cannot be read" >&2
		exit 1
	fi
	echo '{"region": {"sensitive": false, "type": "string", "value": "eu-north-1"}}'
	exit 0
	;;
esac

exit 10
