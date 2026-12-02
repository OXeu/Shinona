package sshsandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

var _ sandbox.PortPreviewWorkspace = (*workspace)(nil)

// Separate the addresses because a container can belong to several networks.
const previewIPFormat = `{{range .NetworkSettings.Networks}}{{println .IPAddress}}{{end}}`

func (w *workspace) PreviewTarget(ctx context.Context, port int) (sandbox.PreviewTarget, error) {
	if port < 1 || port > 65535 {
		return sandbox.PreviewTarget{}, sandbox.ErrInvalidPort
	}
	result, err := w.command(ctx, nil, sandbox.DefaultOutputLimit, "inspect", "-f", previewIPFormat, w.name)
	if err = commandError(result, err); err != nil {
		return sandbox.PreviewTarget{}, fmt.Errorf("inspect the sandbox network: %w", err)
	}
	ip := previewIPv4(result.Stdout)
	if result.Truncated || ip == "" {
		return sandbox.PreviewTarget{}, sandbox.ErrPreviewUnsupported
	}
	address := net.JoinHostPort(ip, strconv.Itoa(port))
	ctx, cancel := context.WithCancel(ctx)
	tunnel := &previewTunnel{workspace: w, address: address, ctx: ctx, cancel: cancel}
	return sandbox.PreviewTarget{
		TargetURL:   &url.URL{Scheme: "http", Host: address},
		DialContext: tunnel.dial,
		Close:       tunnel.close,
	}, nil
}

// The target owns its channels. The workspace still owns the SSH client.
type previewTunnel struct {
	workspace *workspace
	address   string
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	dials     sync.WaitGroup
	channels  []*previewChannel
}

func (t *previewTunnel) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	t.mu.Lock()
	if err := t.ctx.Err(); err != nil {
		t.mu.Unlock()
		return nil, err
	}
	t.dials.Add(1)
	t.mu.Unlock()
	defer t.dials.Done()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(t.ctx, cancel)
	defer stop()
	channel, err := t.workspace.dialPreview(ctx, t.address)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	t.channels = append(t.channels, channel)
	t.mu.Unlock()
	return channel, nil
}

func (t *previewTunnel) close() error {
	t.mu.Lock()
	t.cancel()
	t.mu.Unlock()
	t.dials.Wait()

	var err error
	for _, channel := range t.channels {
		err = errors.Join(err, channel.Close())
	}
	return err
}

func (w *workspace) dialPreview(ctx context.Context, address string) (*previewChannel, error) {
	w.inUse.RLock()
	defer w.inUse.RUnlock()
	if w.closed.Load() {
		return nil, net.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()

	// OpenChannel has no cancellation of its own. Give a responsive shared
	// transport time to finish the open before discarding a stalled one.
	opened := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		grace := time.NewTimer(w.cleanup)
		defer grace.Stop()
		select {
		case <-opened:
		case <-grace.C:
			w.abortTransport()
		}
	})
	defer stop()
	conn, err := w.client.Dial("tcp", address)
	close(opened)
	if err != nil && ctx.Err() == nil {
		return nil, err
	}
	var channel *previewChannel
	if conn != nil {
		channel = &previewChannel{Conn: conn, cleanup: w.cleanup, abort: w.abortTransport}
	}
	if ctx.Err() != nil {
		if channel != nil {
			_ = channel.Close()
		}
		return nil, ctx.Err()
	}
	return channel, nil
}

type previewChannel struct {
	net.Conn
	cleanup time.Duration
	abort   func()
	once    sync.Once
	err     error
}

func (c *previewChannel) Close() error {
	c.once.Do(func() {
		timer := time.AfterFunc(c.cleanup, c.abort)
		defer timer.Stop()
		err := c.Conn.Close()
		if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
			c.err = err
		}
	})
	return c.err
}

func previewIPv4(output string) string {
	for field := range strings.FieldsSeq(output) {
		ip, err := netip.ParseAddr(field)
		if err == nil && ip.Is4() && !ip.IsUnspecified() && !ip.IsLoopback() {
			return ip.String()
		}
	}
	return ""
}
