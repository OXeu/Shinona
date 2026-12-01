package sandbox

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
