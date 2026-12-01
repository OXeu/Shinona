package sandbox

// Linux proc stat has 19 fields between the process name and the start time.
const terminalProcessScript = `
process_identity() {
	kill -0 "$1" 2>/dev/null || return 1
	IFS= read -r proc 2>/dev/null < "/proc/$1/stat" || return 1
	set -- ${proc##*) }
	case "$1" in Z|X|x) return 1 ;; esac
	group=$3
	shift 19
	identity=$1
}
`

const terminalHelpers = terminalProcessScript + `
set -eu
root=${SHINONA_TERMINAL_ROOT:-$1}
session=${2-}

terminal_path() {
	# .lock is a valid ID and has a separate path from the directory lock.
	case "$1" in .lock) dir=$root/.lock~ ;; *) dir=$root/$1 ;; esac
}

terminal_dirs() {
	for path in "$root"/* "$root"/.[!.]* "$root"/..?*; do
		case "${path##*/}" in .lock|.removed~*) continue ;; esac
		[ -f "$path/session" ] && printf '%s\n' "$path"
	done
	return 0
}

terminal_owner() { IFS= read -r owner 2>/dev/null < "$dir/session"; }

terminal_state() {
	state=failed
	if [ -f "$dir/exit" ]; then
		state=exited
	elif IFS= read -r pid 2>/dev/null < "$dir/pid"; then
		case "$pid" in ''|0*|1|*[!0-9]*) return ;; esac
		if process_identity "$pid" && IFS= read -r started 2>/dev/null < "$dir/started" && [ "$started" = "$identity" ]; then
			state=running
		fi
	elif [ -n "$(find "$dir/starting" -newermt '5 seconds ago' -print 2>/dev/null)" ]; then
		state=starting
	fi
	[ ! -f "$dir/exit" ] || state=exited
}

terminal_lock() {
	attempt=0
	until mkdir "$root/.lock" 2>/dev/null; do
		if [ -n "$(find "$root/.lock" -maxdepth 0 ! -newermt "30 seconds ago" -print 2>/dev/null)" ]; then
			rmdir "$root/.lock" 2>/dev/null || :
		fi
		attempt=$((attempt + 1))
		[ "$attempt" -lt 400 ] || return 1
		sleep 0.02
	done
	trap 'rmdir "$root/.lock"' EXIT
	trap 'exit 1' HUP INT TERM
}

terminal_remove() {
	trash=$root/.removed~${dir##*/}.$$
	mv -T -- "$dir" "$trash"
	rm -rf -- "$trash"
}

terminal_prune() {
	terminal_state
	case "$state" in
		exited) age_file=$dir/exit ;;
		failed) age_file=$dir; [ ! -f "$dir/failed" ] || age_file=$dir/failed ;;
		*) return ;;
	esac
	if [ -n "$(find "$age_file" -maxdepth 0 -mmin +9 -print 2>/dev/null)" ]; then
		terminal_remove
	elif [ "$state" = failed ] && [ ! -f "$dir/failed" ]; then
		touch -r "$dir" "$dir/failed"
	fi
}

terminal_wait() {
	attempt=0
	while [ -f "$dir/starting" ] && [ ! -f "$dir/pid" ] && [ ! -f "$dir/exit" ] && [ "$attempt" -lt 100 ]; do
		sleep 0.02
		attempt=$((attempt + 1))
	done
}

terminal_record() {
	IFS= read -r number < "$dir/number"
	printf '%s %s %s\n' "$1" "$number" "$state"
}

terminal_match() { terminal_owner && [ "$owner" = "$session" ]; }
terminal_present() { terminal_match || { printf 'NOT_FOUND\n'; exit 0; }; }
terminal_enter() {
	if ! cd "$dir" 2>/dev/null; then printf 'NOT_FOUND\n'; exit 0; fi
	dir=.
	terminal_present
}
terminal_available() { [ "$state" = running ] || { printf 'UNAVAILABLE\n'; exit 0; }; }
`

const terminalCreateScript = terminalHelpers + `
id=$3 cols=$4 rows=$5 max_session=$6 max_sandbox=$7 python_worker=$8 script_worker=$9
if command -v python3 >/dev/null 2>&1; then
	set -- python3 -c "$python_worker"
elif command -v script >/dev/null 2>&1; then
	set -- sh -c "$script_worker" terminal-worker
else
	printf 'UNAVAILABLE\n'; exit 0
fi
shell_umask=$(umask)
umask 077
mkdir -p "$root"
terminal_lock
total=0 count=0 next=1
while IFS= read -r dir; do
	[ -n "$dir" ] || continue
	terminal_prune
	terminal_owner || continue
	case "$state" in starting|running) total=$((total + 1)) ;; esac
	[ "$owner" = "$session" ] || continue
	IFS= read -r number < "$dir/number"
	[ "$number" -lt "$next" ] || next=$((number + 1))
	case "$state" in starting|running) count=$((count + 1)) ;; esac
done <<SCAN
$(terminal_dirs)
SCAN

terminal_path "$id"
if [ -d "$dir" ]; then
	terminal_present
elif [ "$count" -ge "$max_session" ] || [ "$total" -ge "$max_sandbox" ]; then
	printf 'LIMIT\n'; exit 0
else
	mkdir -m 700 -- "$dir"
	if ! (printf '%s\n' "$session" > "$dir/session" && printf '%s\n' "$next" > "$dir/number" &&
		mkfifo -m 600 "$dir/input.fifo" && : > "$dir/starting"); then
		terminal_remove
		exit 1
	fi
	(
		workdir=$PWD
		cd "$dir"
		if command -v setsid >/dev/null 2>&1; then
			setsid "$@" "$workdir" "$cols" "$rows" "$shell_umask" </dev/null >/dev/null 2>&1 &
		elif command -v nohup >/dev/null 2>&1; then
			nohup "$@" "$workdir" "$cols" "$rows" "$shell_umask" </dev/null >/dev/null 2>&1 &
		else
			(trap '' HUP; exec "$@" "$workdir" "$cols" "$rows" "$shell_umask") </dev/null >/dev/null 2>&1 &
		fi
	)
fi
trap - EXIT HUP INT TERM
rmdir "$root/.lock"
terminal_wait
terminal_present
terminal_state
printf 'OK\n'
terminal_record "$id"
`

const terminalListScript = terminalHelpers + `
printf 'OK\n'
[ -d "$root" ] || exit 0
terminal_lock
while IFS= read -r dir; do
	[ -n "$dir" ] || continue
	terminal_prune
	terminal_match || continue
	case "$state" in
		starting|running)
			id=${dir##*/}
			[ "$id" != .lock~ ] || id=.lock
			terminal_record "$id"
			;;
	esac
done <<SCAN
$(terminal_dirs)
SCAN
`
