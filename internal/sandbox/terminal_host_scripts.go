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
			(trap '' HUP; exec "$@" "$workdir" "$cols" "$rows") </dev/null >/dev/null 2>&1 &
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

const terminalScriptWorker = terminalProcessScript + `
set -eu
workdir=$1 cols=$2 rows=$3 shell_umask=$4 shell_env=${SHELL-}
export workdir cols rows shell_umask shell_env TERM=xterm-256color
[ ! -f closing ] || exit 0
: > script-backend
exec 3<>input.fifo

# Split script's flushed transcript into append-only segments as it arrives.
mkdir record
mkfifo -m 600 record/log.0
exec 4<>record/log.0
split -b 131072 -d -a 18 --filter='
	index=${FILE#part.}
	index=${index#"${index%%[!0]*}"}
	base=$((${index:-0} * 131072))
	if [ "$base" -ge 393216 ]; then rm -f "log.$((base - 393216))"; fi
	exec cat > "log.$base"
' - part. <record/log.0 3>&- 4>&- &
logger=$!
SHELL=/bin/sh script -q -f -e -c '
	tty_path=$(tty) && [ -n "$tty_path" ] && printf "%s\n" "$tty_path" > tty.tmp &&
		stty rows "$rows" cols "$cols" && mv -f tty.tmp tty || exit 1
	cd "$workdir" && umask "$shell_umask" || exit 1
	if [ -n "$shell_env" ]; then export SHELL="$shell_env"; else unset SHELL; fi
	if command -v bash >/dev/null 2>&1; then exec bash -i; fi
	exec sh -i
' record/log.0 <&3 3>&- 4>&- >/dev/null 2>&1 &
worker=$!
trap 'kill -s TERM "$worker" 2>/dev/null || :' TERM
attempt=0
while [ ! -f tty ] && process_identity "$worker" && [ "$attempt" -lt 100 ]; do
	sleep 0.02
	attempt=$((attempt + 1))
done
if [ -f tty ] && [ ! -f closing ]; then
	process_identity "$$"
	printf '%s\n' "$identity" > started.tmp && mv -f started.tmp started
	printf '%s\n' "$$" > pid.tmp && mv -f pid.tmp pid
	rm -f starting
else
	kill -s TERM "$worker" 2>/dev/null || :
fi
rc=0
wait "$worker" || rc=$?
wait "$worker" 2>/dev/null || :
exec 4>&-
wait "$logger" || rc=1
printf '%s\n' "$rc" > exit.tmp && mv -f exit.tmp exit
`

const terminalPythonWorker = `
import errno
import fcntl
import os
import pty
import select
import shutil
import signal
import struct
import sys
import termios
import time

SEGMENT_SIZE = 131072

def publish(name, value):
    with open(name + ".tmp", "w") as file:
        file.write(str(value) + "\n")
    os.replace(name + ".tmp", name)

def resize(fd, cols, rows):
    fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))

def shell(master, slave, workdir):
    os.close(master)
    os.setsid()
    fcntl.ioctl(slave, termios.TIOCSCTTY, 0)
    for fd in range(3):
        os.dup2(slave, fd)
    os.close(slave)
    os.chdir(workdir)
    os.umask(int(sys.argv[4], 8))
    os.environ["TERM"] = "xterm-256color"
    program = shutil.which("bash") or "sh"
    os.execlp(program, program, "-i")

class History:
    def __init__(self):
        self.offset = 0
        self.file = None

    def append(self, data):
        while data:
            within = self.offset % SEGMENT_SIZE
            if not within:
                if self.file is not None:
                    self.file.close()
                if self.offset >= 3 * SEGMENT_SIZE:
                    os.unlink("log." + str(self.offset - 3 * SEGMENT_SIZE))
                self.file = open("log." + str(self.offset), "ab", buffering=0)
            count = self.file.write(data[:SEGMENT_SIZE - within])
            self.offset += count
            data = data[count:]

def signal_shell(master, child, sig):
    groups = {child}
    try:
        groups.add(os.tcgetpgrp(master))
    except OSError:
        pass
    for group in groups:
        if group > 0 and group != os.getpgrp():
            try:
                os.killpg(group, sig)
            except ProcessLookupError:
                if group == child:
                    try:
                        os.kill(child, sig)
                    except ProcessLookupError:
                        pass

def serve(master, fifo, child):
    flags = {"stop": None, "resize": None}
    signal.signal(signal.SIGTERM, lambda *_: flags.update(stop=time.monotonic()))
    signal.signal(signal.SIGUSR1, lambda *_: flags.update(resize=None))
    with open("/proc/self/stat") as stat:
        publish("started", stat.read().rsplit(") ", 1)[1].split()[19])
    publish("pid", os.getpid())
    os.unlink("starting")
    history = History()
    pending = b""
    stopped = False
    drain_until = None
    while True:
        if flags["stop"] is not None:
            if not stopped:
                signal_shell(master, child, signal.SIGTERM)
                signal_shell(master, child, signal.SIGHUP)
                stopped = True
            if time.monotonic() - flags["stop"] >= 0.08:
                signal_shell(master, child, signal.SIGKILL)
        try:
            stamp = os.stat("resize").st_mtime_ns
            if stamp != flags["resize"]:
                with open("resize") as file:
                    resize(master, *map(int, file.read().split()))
                flags["resize"] = stamp
        except FileNotFoundError:
            pass
        readers = [master, fifo] if len(pending) < 65536 else [master]
        ready, writable, _ = select.select(readers, [master] if pending else [], [], 0.02)
        if master in ready:
            try:
                data = os.read(master, 16384)
            except OSError as error:
                if error.errno != errno.EIO:
                    raise
                data = b""
            if data:
                history.append(data)
            else:
                time.sleep(0.01)
        if os.waitid(os.P_PID, child, os.WEXITED | os.WNOHANG | os.WNOWAIT):
            if drain_until is None:
                drain_until = time.monotonic() + 0.1
            if master not in ready or not data or time.monotonic() >= drain_until:
                signal_shell(master, child, signal.SIGHUP)
                return os.waitpid(child, 0)[1]
        if fifo in ready:
            pending += os.read(fifo, 4096)
        if writable:
            try:
                pending = pending[os.write(master, pending):]
            except OSError as error:
                if error.errno == errno.EIO:
                    pending = b""
                elif error.errno != errno.EAGAIN:
                    raise

if not os.path.exists("closing"):
    if os.getsid(0) != os.getpid():
        os.setsid()
    master, slave = pty.openpty()
    resize(slave, int(sys.argv[2]), int(sys.argv[3]))
    child = os.fork()
    if child == 0:
        try:
            shell(master, slave, sys.argv[1])
        finally:
            os._exit(127)
    os.close(slave)
    os.set_blocking(master, False)
    fifo = os.open("input.fifo", os.O_RDWR | os.O_NONBLOCK)
    try:
        status = serve(master, fifo, child)
    finally:
        os.close(master)
        os.close(fifo)
    publish("exit", os.WEXITSTATUS(status) if os.WIFEXITED(status) else 128 + os.WTERMSIG(status))
`
