package sandbox

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const defaultTerminalHostRoot = "/tmp/.shinona-terminals"

var (
	terminalIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
)

func ListSandboxTerminals(ctx context.Context, ws Workspace, session string) ([]TerminalInfo, error) {
	if err := validateTerminalID(session); err != nil {
		return nil, err
	}
	output, err := execTerminal(ctx, ws, "terminal-list", terminalListScript, session)
	if err != nil {
		return nil, err
	}
	header, lines, _ := strings.Cut(output, "\n")
	if header != "OK" {
		return nil, errTerminalProtocol
	}
	terminals := make([]TerminalInfo, 0)
	for line := range strings.SplitSeq(strings.TrimSuffix(lines, "\n"), "\n") {
		if line == "" {
			continue
		}
		info, err := parseTerminalInfo(session, line)
		if err != nil {
			return nil, err
		}
		terminals = append(terminals, info)
	}
	slices.SortFunc(terminals, func(a, b TerminalInfo) int { return a.Number - b.Number })
	return terminals, nil
}

func CreateSandboxTerminal(ctx context.Context, ws Workspace, opts TerminalCreateOptions) (TerminalInfo, error) {
	if err := validateTerminalKey(opts.Session, opts.ID); err != nil {
		return TerminalInfo{}, err
	}
	size, valid := opts.Size.DefaultOrValid()
	if !valid {
		return TerminalInfo{}, errors.New("invalid terminal size")
	}
	if opts.MaxPerSession <= 0 {
		opts.MaxPerSession = 8
	}
	if opts.MaxPerSandbox <= 0 {
		opts.MaxPerSandbox = 32
	}
	output, err := execTerminal(ctx, ws, "terminal-create", terminalCreateScript, opts.Session, opts.ID,
		terminalDimension(size.Cols), terminalDimension(size.Rows),
		strconv.Itoa(opts.MaxPerSession), strconv.Itoa(opts.MaxPerSandbox),
		terminalPythonWorker, terminalScriptWorker)
	if err != nil {
		return TerminalInfo{}, err
	}
	header, line, ok := strings.Cut(output, "\n")
	if !ok || header != "OK" {
		return TerminalInfo{}, errTerminalProtocol
	}
	info, err := parseTerminalInfo(opts.Session, line)
	if err != nil || info.ID != opts.ID {
		return TerminalInfo{}, errTerminalProtocol
	}
	return info, nil
}

func PollSandboxTerminal(
	ctx context.Context, ws Workspace, session, id string, offset uint64, maxBytes int,
) (TerminalPollResult, error) {
	if err := validateTerminalKey(session, id); err != nil {
		return TerminalPollResult{}, err
	}
	limit := terminalPollLimit(maxBytes)
	output, err := execTerminal(ctx, ws, "terminal-poll", terminalPollScript, session, id,
		strconv.FormatUint(offset, 10), strconv.Itoa(limit), "0")
	if err != nil {
		return TerminalPollResult{}, err
	}
	return parseTerminalPoll(output, limit)
}

func InputSandboxTerminal(
	ctx context.Context, ws Workspace, session, id string, data []byte, offset *uint64, wait time.Duration, maxBytes int,
) (TerminalPollResult, error) {
	if err := validateTerminalKey(session, id); err != nil {
		return TerminalPollResult{}, err
	}
	if len(data) > TerminalChunkSize {
		return TerminalPollResult{}, errors.New("terminal input exceeds chunk size")
	}
	cursor := ""
	if offset != nil {
		cursor = strconv.FormatUint(*offset, 10)
	}
	wait = min(max(wait, 0), 200*time.Millisecond)
	limit := terminalPollLimit(maxBytes)
	output, err := execTerminal(ctx, ws, "terminal-input", terminalInputScript, session, id,
		cursor, strconv.Itoa(limit), strconv.FormatInt(wait.Milliseconds(), 10),
		base64.StdEncoding.EncodeToString(data))
	if err != nil {
		return TerminalPollResult{}, err
	}
	if offset == nil {
		return TerminalPollResult{}, terminalOK(output)
	}
	return parseTerminalPoll(output, limit)
}

func ResizeSandboxTerminal(ctx context.Context, ws Workspace, session, id string, size TerminalSize) error {
	if err := validateTerminalKey(session, id); err != nil {
		return err
	}
	if !size.Valid() {
		return errors.New("invalid terminal size")
	}
	return runTerminal(ctx, ws, "terminal-resize", terminalResizeScript, session, id,
		terminalDimension(size.Cols), terminalDimension(size.Rows))
}

func CloseSandboxTerminal(ctx context.Context, ws Workspace, session, id string) error {
	if err := validateTerminalKey(session, id); err != nil {
		return err
	}
	return runTerminal(ctx, ws, "terminal-close", terminalCloseScript, session, id)
}

func CloseSessionTerminals(ctx context.Context, ws Workspace, session string) error {
	if err := validateTerminalID(session); err != nil {
		return err
	}
	return runTerminal(ctx, ws, "terminal-close-session", terminalCloseManyScript, session)
}

func CloseAllSandboxTerminals(ctx context.Context, ws Workspace) error {
	return runTerminal(ctx, ws, "terminal-close-all", terminalCloseManyScript, "")
}

func validateTerminalID(id string) error {
	if id == "." || id == ".." || !terminalIDPattern.MatchString(id) {
		return errors.New("invalid terminal or session ID")
	}
	return nil
}

func validateTerminalKey(session, id string) error {
	if err := validateTerminalID(session); err != nil {
		return err
	}
	return validateTerminalID(id)
}

func terminalDimension(size uint32) string {
	return strconv.FormatUint(uint64(size), 10)
}

func terminalPollLimit(size int) int {
	if size <= 0 {
		return TerminalPollChunkSize
	}
	return min(size, TerminalPollChunkSize)
}

func runTerminal(ctx context.Context, ws Workspace, name, script string, args ...string) error {
	output, err := execTerminal(ctx, ws, name, script, args...)
	if err != nil {
		return err
	}
	return terminalOK(output)
}

func execTerminal(ctx context.Context, ws Workspace, name, script string, args ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	result, err := ws.Exec(ctx, Command{
		Program: "sh", Args: append([]string{"-c", script, name, defaultTerminalHostRoot}, args...), StdoutLimit: MaxFileBytes,
	})
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	if result.ExitCode != 0 {
		return "", fmt.Errorf("%s exited with status %d: %s", name, result.ExitCode, strings.TrimSpace(result.Stderr))
	}
	if result.Truncated {
		return "", errTerminalProtocol
	}
	switch strings.TrimSpace(result.Stdout) {
	case "NOT_FOUND":
		return "", ErrTerminalNotFound
	case "LIMIT":
		return "", ErrTerminalLimit
	case "UNAVAILABLE":
		return "", ErrTerminalUnavailable
	default:
		return result.Stdout, nil
	}
}

// Poll and input share the same lock-free segment reader and response protocol.
const terminalPollHelpers = terminalHelpers + `
terminal_path "$3"
terminal_enter
offset=$4 limit=$5 wait_ms=$6
export LC_ALL=C

# Clamp uint64 request offsets using decimal comparison before shell arithmetic.
segment_bounds() {
	snapshot_attempt=0
	while [ "$snapshot_attempt" -lt 8 ]; do
		segments=$(printf '%s\n' log.[0-9]* | sort -t . -k2,2n)
		set -- $segments
		start=0 end=0
		[ "$1" != 'log.[0-9]*' ] || return 0
		start=${1#log.}
		for newest do :; done
		if size=$(stat -c %s -- "$newest" 2>/dev/null); then
			end=$((${newest#log.} + size))
			return 0
		fi
		snapshot_attempt=$((snapshot_attempt + 1))
	done
	return 1
}

poll_clock() {
	IFS='. ' read -r seconds fraction rest < /proc/uptime
	now=$((seconds * 100 + 1$fraction - 100))
}

read_terminal_data() {
	cursor=$1 remaining=$2
	for file in $segments; do
		[ "$remaining" -gt 0 ] || break
		size=$(stat -c %s -- "$file" 2>/dev/null) || continue
		skip=$((cursor - ${file#log.}))
		[ "$skip" -ge 0 ] || return 1
		[ "$skip" -lt "$size" ] || continue
		count=$((size - skip))
		[ "$count" -le "$remaining" ] || count=$remaining
		dd if="$file" iflag=skip_bytes,count_bytes skip="$skip" count="$count" status=none 2>/dev/null || return 1
		cursor=$((cursor + count)) remaining=$((remaining - count))
	done
}

terminal_poll() {
	poll_clock
	deadline=$((now + (wait_ms + 9) / 10))
	while :; do
		terminal_state
		segment_bounds
		poll_clock
		if [ "$now" -ge "$deadline" ] || [ "$state" != running ] || [ "$end" -gt "$offset" ] 2>/dev/null; then
			break
		fi
		sleep 0.01
	done
	attempt=0
	while [ "$attempt" -lt 8 ]; do
		truncated=0 more=0 cursor=$end
		if [ "${#offset}" -lt "${#end}" ] || { [ "${#offset}" -eq "${#end}" ] && [ "$offset" \< "$end" ]; }; then
			cursor=$offset
		fi
		if [ "$cursor" -lt "$start" ]; then truncated=1; cursor=$start; fi
		count=$((end - cursor))
		[ "$count" -le "$limit" ] || count=$limit
		data=$(read_terminal_data "$cursor" "$count" | base64 -w 0)
		padding=0
		case "$data" in *==) padding=2 ;; *=) padding=1 ;; esac
		if [ "$((${#data} / 4 * 3 - padding))" -eq "$count" ]; then
			next=$((cursor + count))
			[ "$next" -ge "$end" ] || more=1
			printf 'OK %s %s %s %s\n%s\n' "$state" "$next" "$more" "$truncated" "$data"
			return
		fi
		attempt=$((attempt + 1))
		segment_bounds
	done
	return 1
}
`

const terminalPollScript = terminalPollHelpers + `terminal_poll`

const terminalInputScript = terminalPollHelpers + `
terminal_state
if [ "$state" = running ] && [ -n "$7" ]; then
	if ! timeout 0.2 sh -c 'printf "%s" "$1" | base64 -d > input.fifo' terminal-writer "$7"; then
		terminal_state
		[ "$state" != running ] || { printf 'UNAVAILABLE\n'; exit 0; }
	fi
fi
if [ -n "$offset" ]; then
	terminal_poll
else
	terminal_available
	printf 'OK\n'
fi
`

const terminalResizeScript = terminalHelpers + `
terminal_path "$3"
terminal_enter
terminal_state
terminal_available
resize=$(mktemp ./resize.XXXXXXXX)
trap 'rm -f -- "$resize"' EXIT
printf '%s %s\n' "$4" "$5" > "$resize"
mv -f -- "$resize" resize
if [ -f script-backend ]; then
	# Older script workers may have recorded the path without a newline.
	tty=''
	{ IFS= read -r tty 2>/dev/null < tty || [ -n "${tty-}" ]; } && [ -n "$tty" ] && stty -F "$tty" rows "$5" cols "$4" || {
		printf 'UNAVAILABLE\n'; exit 0
	}
else
	kill -s USR1 "$pid" 2>/dev/null || { printf 'UNAVAILABLE\n'; exit 0; }
fi
printf 'OK\n'
`
const terminalCloseHelpers = terminalHelpers + `
terminal_stop() {
	: > "$dir/closing"
	terminal_wait
	terminal_state
	if [ "$state" = running ]; then
		target=$pid
		[ "$group" != "$pid" ] || target=-$pid
		kill -s TERM -- "$target" 2>/dev/null || :
		sleep 0.2
		if process_identity "$pid" && [ "$identity" = "$started" ]; then
			kill -s KILL -- "$target" 2>/dev/null || :
		fi
	fi
	terminal_remove
}
`

const terminalCloseScript = terminalCloseHelpers + `
terminal_path "$3"
terminal_present
terminal_lock
terminal_present
terminal_stop
printf 'OK\n'
`

const terminalCloseManyScript = terminalCloseHelpers + `
if [ -d "$root" ]; then
	terminal_lock
	while IFS= read -r dir; do
		[ -n "$dir" ] || continue
		terminal_owner || continue
		[ -z "$session" ] || [ "$owner" = "$session" ] || continue
		terminal_stop
	done <<SCAN
$(terminal_dirs)
SCAN
fi
printf 'OK\n'
`
