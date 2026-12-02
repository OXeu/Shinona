package sandbox

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestParseListeningPorts(t *testing.T) {
	// Each row carries the proc table name, local_address, and socket inode.
	const rows = `1
tcp6 00000000000000000000000000000000:1F90 600
tcp 0100007F:1F90 100
tcp 00000000:1F90 101
tcp 0201A8C0:1F90 102
tcp6 00000000000000000000000001000000:0BB8 601
tcp6 00000000000000000000000000000000:0FA0 602
tcp 0100007F:0FA0 103
tcp6 0000000000000000FFFF00000100007F:0539 603
tcp6 B80D0120000000000000000042000000:01BB 604
tcp 0100007F:01BB 104
tcp6 B80D0120000000000000000042000000:01BC 605
tcp 0100007F:FFFF 105
tcp 00000000:0001 106
tcp 00000000:C33F 107
tcp6 00000000000000000000000000000000:C33F 606
tcp 00000000:0000 108
tcp 00000000:10000 109
tcp 00000000:0x12 110
tcp 0000000Z:0016 111
tcp6 0100007F:0002 607
udp 0100007F:1194 200
tcp no-colon 112
proc 101 dev server
proc 101 later child
proc 601 node
proc 602
proc 602   vite
proc 102 other worker
`
	want := []ListeningPort{
		{Port: 1, Address: "0.0.0.0", Protocol: "tcp"},
		{Port: 443, Address: "127.0.0.1", Protocol: "tcp"},
		{Port: 444, Address: "2001:db8::42", Protocol: "tcp6"},
		{Port: 1337, Address: "::ffff:127.0.0.1", Protocol: "tcp6"},
		{Port: 3000, Address: "::1", Protocol: "tcp6", Process: "node"},
		{Port: 4000, Address: "::", Protocol: "tcp6", Process: "vite"},
		{Port: 8080, Address: "0.0.0.0", Protocol: "tcp", Process: "dev server"},
		{Port: 65535, Address: "127.0.0.1", Protocol: "tcp"},
	}
	if got := parseListeningPorts(rows); !slices.Equal(got, want) {
		t.Errorf("ports = %+v, want %+v", got, want)
	}
}

func TestParseListeningPortsBigEndian(t *testing.T) {
	const rows = `256
tcp C0A80101:0050 7
tcp6 20010DB8000000000000000000000001:01BB 8
tcp6 00000000000000000000000000000001:0BB8 9
`
	want := []ListeningPort{
		{Port: 80, Address: "192.168.1.1", Protocol: "tcp"},
		{Port: 443, Address: "2001:db8::1", Protocol: "tcp6"},
		{Port: 3000, Address: "::1", Protocol: "tcp6"},
	}
	if got := parseListeningPorts(rows); !slices.Equal(got, want) {
		t.Errorf("ports = %+v, want %+v", got, want)
	}
}

type listeningPortWorkspace struct {
	Workspace
	exec func(context.Context, Command) (Result, error)
}

func (w listeningPortWorkspace) Exec(ctx context.Context, command Command) (Result, error) {
	return w.exec(ctx, command)
}

func TestDetectListeningPorts(t *testing.T) {
	remoteErr := errors.New("exec failed")
	for _, tc := range []struct {
		name   string
		result Result
		err    error
		want   error
	}{
		{name: "empty", result: Result{Stdout: "1\n"}},
		{name: "no readable tables", result: Result{ExitCode: 1}, want: ErrPreviewUnsupported},
		{name: "truncated", result: Result{Truncated: true}, want: ErrPreviewUnsupported},
		{name: "exec failed", err: remoteErr, want: remoteErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := listeningPortWorkspace{exec: func(_ context.Context, command Command) (Result, error) {
				if command.Program != "sh" || !slices.Equal(command.Args, []string{"-c", listeningPortsScript}) ||
					!strings.Contains(command.Args[1], `$4 == "0A"`) {
					t.Errorf("unexpected discovery command: %+v", command)
				}
				return tc.result, tc.err
			}}
			ports, err := DetectListeningPorts(t.Context(), ws)
			if !errors.Is(err, tc.want) || len(ports) != 0 {
				t.Errorf("DetectListeningPorts = %v, %v, want no ports and %v", ports, err, tc.want)
			}
			if err == nil && ports == nil {
				t.Error("empty discovery should return an empty slice")
			}
		})
	}
}
