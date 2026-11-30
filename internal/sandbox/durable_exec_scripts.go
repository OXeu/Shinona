package sandbox

// Arguments and paths enter the scripts as positional parameters. The worker
// writes command output to files so it can outlive the workspace Exec stream.
const durableWorkerScript = `
dir=$1
mode=$2
shift 2

if [ "$mode" = group ]; then
	: > "$dir/group" || exit 1
else
	"$@" </dev/null >"$dir/stdout" 2>"$dir/stderr" &
	child=$!
	printf '%s\n' "$child" > "$dir/child" || exit 1
fi
printf '%s\n' "$$" > "$dir/pid.tmp" && mv -f "$dir/pid.tmp" "$dir/pid" || exit 1
rm -f "$dir/starting"

if [ "$mode" = group ]; then
	"$@" </dev/null >"$dir/stdout" 2>"$dir/stderr"
else
	wait "$child"
fi
rc=$?
printf '%s\n' "$rc" > "$dir/exit.tmp" && mv -f "$dir/exit.tmp" "$dir/exit"
`

const durableShellHelpers = `
dir=$1

durable_size() {
	if [ -f "$1" ]; then
		wc -c < "$1"
	else
		printf '0\n'
	fi
}

durable_report_output() {
	if [ -f "$dir/exit" ]; then
		IFS= read -r rc < "$dir/exit" || return 1
		status="DONE $rc"
	else
		status=RUNNING
	fi
	stdout=$(durable_size "$dir/stdout") || return 1
	stderr=$(durable_size "$dir/stderr") || return 1
	printf '%s %s %s\n' "$status" "$stdout" "$stderr"
}

durable_pid() {
	IFS= read -r pid 2>/dev/null < "$1" || return 1
	case "$pid" in ''|0*|1|*[!0-9]*) return 1 ;; esac
	printf '%s\n' "$pid"
}

durable_alive() {
	kill -0 "$1" 2>/dev/null || return 1
	# A detached process may remain a zombie until the sandbox reaps it.
	if IFS= read -r stat 2>/dev/null < "/proc/$1/stat"; then
		case "${stat##*) }" in Z\ *|X\ *) return 1 ;; esac
	fi
	return 0
}

durable_running() {
	pid=$(durable_pid "$dir/pid") || pid=$(durable_pid "$dir/starting") || return 1
	durable_alive "$pid"
}

durable_wait_for_pid() {
	attempt=0
	while [ "$attempt" -lt 40 ] && [ ! -f "$dir/pid" ] && [ ! -f "$dir/exit" ]; do
		sleep 0.05 2>/dev/null || { sleep 1; break; }
		attempt=$((attempt + 1))
	done
}

durable_probe() {
	if [ ! -f "$dir/exit" ] && ! durable_running; then
		# Recheck in case the worker replaced its starting marker or exited.
		if ! durable_running && [ ! -f "$dir/exit" ]; then
			printf 'LOST\n'
			return
		fi
	fi
	durable_report_output
}
`

const durableStartScript = durableShellHelpers + `
worker=$2
shift 2
root=${dir%/*}
mkdir -p "$root" || exit 1
if mkdir -m 700 "$dir" 2>/dev/null; then
	printf '%s\n' "$$" > "$dir/starting" || exit 1
	if command -v setsid >/dev/null 2>&1; then
		setsid sh -c "$worker" sh "$dir" group "$@" </dev/null >/dev/null 2>&1 &
	elif command -v nohup >/dev/null 2>&1; then
		nohup sh -c "$worker" sh "$dir" child "$@" </dev/null >/dev/null 2>&1 &
	else
		(trap '' HUP; exec sh -c "$worker" sh "$dir" child "$@") </dev/null >/dev/null 2>&1 &
	fi
	find "$root" -mindepth 2 -maxdepth 2 -name exit -type f -mmin +60 -exec sh -c '
		current=$1
		shift
		for exit_file do
			old=${exit_file%/*}
			[ "$old" != "$current" ] || continue
			mkdir "$old/pruning" 2>/dev/null || continue
			if [ -n "$(find "$exit_file" -mmin +60 -print 2>/dev/null)" ]; then
				# Remove the completed job from its key before deleting its files.
				expired=$old.expired-$$
				if [ ! -e "$expired" ] && mv "$old" "$expired"; then
					rm -rf "$expired"
					continue
				fi
			fi
			rmdir "$old/pruning"
		done
	' sh "$dir" {} + >/dev/null 2>&1 || :
elif [ ! -d "$dir" ]; then
	exit 1
fi
durable_wait_for_pid
durable_probe
`

const durableProbeScript = durableShellHelpers + `durable_probe`

const durableOutputScript = durableShellHelpers + `durable_report_output`

const durableStopScript = durableShellHelpers + `
if [ -f "$dir/starting" ]; then
	durable_wait_for_pid
fi
if [ ! -f "$dir/exit" ] && pid=$(durable_pid "$dir/pid"); then
	if [ -f "$dir/group" ]; then
		target=-$pid
	else
		target=$(durable_pid "$dir/child") || target=$pid
	fi
	kill -s TERM -- "$target" 2>/dev/null || :
	sleep 0.05 2>/dev/null || sleep 1
	kill -s KILL -- "$target" 2>/dev/null || :
	kill -9 "$pid" 2>/dev/null || :
fi
durable_report_output
`

const durableReadScript = `dd if="$1/$2" bs="$3" count=1 2>/dev/null`
