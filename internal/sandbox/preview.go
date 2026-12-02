package sandbox

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

var (
	ErrPreviewUnsupported = errors.New("sandbox port preview is unavailable")
	ErrInvalidPort        = errors.New("invalid preview port")
)

// EnvdPort is reserved for the E2B sandbox control plane.
const EnvdPort = 49983

type ListeningPort struct {
	Port     int
	Address  string
	Protocol string
	Process  string
}

// PreviewTarget describes an upstream. Call Close, when provided, before
// releasing the workspace that supplied the target.
type PreviewTarget struct {
	TargetURL   *url.URL
	Headers     map[string]string
	NativeURL   string
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
	Close       func() error
}

// PortPreviewWorkspace can route traffic to a port while its workspace is leased.
type PortPreviewWorkspace interface {
	PreviewTarget(ctx context.Context, port int) (PreviewTarget, error)
}

func ValidPreviewPort(port int) bool {
	return port >= 1 && port <= 65535 && port != EnvdPort
}

// Linux renders proc addresses as native-endian 32-bit words. Socket links and
// process names are optional because a template may restrict access to /proc.
const listeningPortsScript = `
export LC_ALL=C
[ -r /proc/net/tcp ] || [ -r /proc/net/tcp6 ] || exit 1
endian=$(printf '\001\000' | od -A n -t u2)
set -- $endian
printf '%s\n' "${1:-1}"
rows=$(
	for protocol in tcp tcp6; do
		file=/proc/net/$protocol
		[ -r "$file" ] || continue
		awk -v protocol="$protocol" '$4 == "0A" { print protocol, $2, $10 }' "$file" 2>/dev/null || exit 1
	done
) || exit 1
[ -n "$rows" ] || exit 0
{
	printf '%s\n' "$rows"
	if command -v readlink >/dev/null 2>&1; then
		for proc in /proc/[0-9]*; do
			[ -r "$proc/comm" ] && [ -r "$proc/fd" ] || continue
			IFS= read -r name 2>/dev/null < "$proc/comm" || continue
			readlink "$proc"/fd/* 2>/dev/null |
				while IFS= read -r link; do
					case "$link" in
						socket:\[*\])
							inode=${link#*\[}
							printf 'proc %s %s\n' "${inode%\]}" "$name";;
					esac
				done
		done
	fi
} | awk '
	$1 == "proc" { if (($2 in inodes) && !seen[$2]++) print; next }
	{ inodes[$3] = 1; print }
'
`

func DetectListeningPorts(ctx context.Context, ws Workspace) ([]ListeningPort, error) {
	result, err := ws.Exec(ctx, Command{Program: "sh", Args: []string{"-c", listeningPortsScript}, StdoutLimit: MaxFileBytes})
	if err != nil {
		return nil, fmt.Errorf("discover listening ports: %w", err)
	}
	if result.ExitCode != 0 || result.Truncated {
		return nil, fmt.Errorf("%w: incomplete listening port output", ErrPreviewUnsupported)
	}
	return parseListeningPorts(result.Stdout), nil
}

type listeningSocket struct {
	ListeningPort
	inode    string
	priority int
}

func parseListeningPorts(output string) []ListeningPort {
	endian, rows, _ := strings.Cut(output, "\n")
	var order binary.ByteOrder = binary.LittleEndian
	if strings.TrimSpace(endian) == "256" {
		order = binary.BigEndian
	}
	sockets := map[int]listeningSocket{}
	names := map[string]string{}
	for line := range strings.SplitSeq(rows, "\n") {
		kind, rest, _ := strings.Cut(line, " ")
		local, value, _ := strings.Cut(rest, " ")
		if kind == "proc" {
			if local != "" && strings.TrimSpace(value) != "" && names[local] == "" {
				names[local] = strings.TrimSpace(value)
			}
			continue
		}
		socket, ok := parseListeningSocket(kind, local, value, order)
		if current, exists := sockets[socket.Port]; ok && (!exists || socket.priority > current.priority) {
			sockets[socket.Port] = socket
		}
	}
	ports := make([]ListeningPort, 0, len(sockets))
	for _, port := range slices.Sorted(maps.Keys(sockets)) {
		socket := sockets[port]
		socket.Process = names[socket.inode]
		ports = append(ports, socket.ListeningPort)
	}
	return ports
}

func parseListeningSocket(protocol, local, inode string, order binary.ByteOrder) (listeningSocket, bool) {
	rawAddress, rawPort, ok := strings.Cut(local, ":")
	port, err := strconv.ParseUint(rawPort, 16, 16)
	if !ok || err != nil || len(rawPort) != 4 || !ValidPreviewPort(int(port)) {
		return listeningSocket{}, false
	}
	size := 4
	switch protocol {
	case "tcp":
	case "tcp6":
		size = 16
	default:
		return listeningSocket{}, false
	}
	if len(rawAddress) != size*2 {
		return listeningSocket{}, false
	}
	var address [16]byte
	if _, err := hex.Decode(address[:size], []byte(rawAddress)); err != nil {
		return listeningSocket{}, false
	}
	for i := 0; i < size; i += 4 {
		binary.BigEndian.PutUint32(address[i:i+4], order.Uint32(address[i:i+4]))
	}
	ip, _ := netip.AddrFromSlice(address[:size])
	priority := 0
	if protocol == "tcp" {
		priority++
	}
	if ip.IsUnspecified() {
		priority += 2
	}
	return listeningSocket{
		Port: int(port), Address: ip.String(), Protocol: protocol,
		inode:    inode,
		priority: priority,
	}, true
}
