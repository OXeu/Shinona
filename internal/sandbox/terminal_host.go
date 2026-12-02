package sandbox

import (
	"cmp"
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
	slices.SortFunc(terminals, func(a, b TerminalInfo) int { return cmp.Compare(a.Number, b.Number) })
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

// ValidTerminalID reports whether id can identify a terminal or its session.
func ValidTerminalID(id string) bool {
	return id != "." && id != ".." && terminalIDPattern.MatchString(id)
}

func validateTerminalID(id string) error {
	if !ValidTerminalID(id) {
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
