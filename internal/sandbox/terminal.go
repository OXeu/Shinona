package sandbox

import (
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
)

const (
	TerminalChunkSize     = 16 << 10
	TerminalPollChunkSize = 32 << 10
	TerminalHistorySize   = 256 << 10
)

var (
	ErrTerminalNotFound    = errors.New("terminal does not exist in sandbox")
	ErrTerminalLimit       = errors.New("terminal limit reached")
	ErrTerminalUnavailable = errors.New("terminal is unavailable in this sandbox")
)

type TerminalSize struct {
	Cols uint32 `json:"cols"`
	Rows uint32 `json:"rows"`
}

func (s TerminalSize) Valid() bool {
	return s.Cols >= 2 && s.Cols <= 500 && s.Rows >= 2 && s.Rows <= 300
}

func (s TerminalSize) DefaultOrValid() (TerminalSize, bool) {
	if s == (TerminalSize{}) {
		return TerminalSize{Cols: 80, Rows: 24}, true
	}
	return s, s.Valid()
}

type TerminalState string

const (
	TerminalStarting TerminalState = "starting"
	TerminalRunning  TerminalState = "running"
	TerminalExited   TerminalState = "exited"
	TerminalFailed   TerminalState = "failed"
)

type TerminalInfo struct {
	ID      string
	Session string
	Number  int
	State   TerminalState
}

type TerminalPollResult struct {
	State     TerminalState
	Offset    uint64
	Data      []byte
	More      bool
	Truncated bool
}

type TerminalCreateOptions struct {
	ID            string
	Session       string
	Size          TerminalSize
	MaxPerSession int
	MaxPerSandbox int
}

var errTerminalProtocol = errors.New("invalid sandbox terminal response")

func parseTerminalState(text string) (TerminalState, bool) {
	state := TerminalState(text)
	switch state {
	case TerminalStarting, TerminalRunning, TerminalExited, TerminalFailed:
		return state, true
	default:
		return "", false
	}
}

func parseTerminalInfo(session, line string) (TerminalInfo, error) {
	fields := strings.Fields(line)
	if len(fields) != 3 || validateTerminalID(fields[0]) != nil {
		return TerminalInfo{}, errTerminalProtocol
	}
	number, err := strconv.Atoi(fields[1])
	state, valid := parseTerminalState(fields[2])
	if err != nil || number <= 0 || !valid {
		return TerminalInfo{}, errTerminalProtocol
	}
	return TerminalInfo{ID: fields[0], Session: session, Number: number, State: state}, nil
}

func parseTerminalPoll(output string, limit int) (TerminalPollResult, error) {
	header, payload, ok := strings.Cut(output, "\n")
	fields := strings.Fields(header)
	if !ok || len(fields) != 5 || fields[0] != "OK" {
		return TerminalPollResult{}, errTerminalProtocol
	}
	state, valid := parseTerminalState(fields[1])
	offset, offsetErr := strconv.ParseUint(fields[2], 10, 64)
	more, moreOK := terminalFlag(fields[3])
	truncated, truncatedOK := terminalFlag(fields[4])
	if !valid || offsetErr != nil || !moreOK || !truncatedOK {
		return TerminalPollResult{}, errTerminalProtocol
	}
	payload = strings.TrimSuffix(payload, "\n")
	if strings.ContainsAny(payload, "\r\n") || len(payload) > base64.StdEncoding.EncodedLen(limit) {
		return TerminalPollResult{}, errTerminalProtocol
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil || len(data) > limit || uint64(len(data)) > offset {
		return TerminalPollResult{}, errTerminalProtocol
	}
	return TerminalPollResult{State: state, Offset: offset, Data: data, More: more, Truncated: truncated}, nil
}

func terminalFlag(value string) (flag, valid bool) {
	return value == "1", value == "0" || value == "1"
}

func terminalOK(output string) error {
	if strings.TrimSpace(output) != "OK" {
		return errTerminalProtocol
	}
	return nil
}
