package sshsandbox

import (
	"context"
	"strconv"
	"sync"
)

const maxTrackedLegacyContainers = 256

type legacyContainerKey struct {
	connection connectionIdentity
	id         string
}

type resourceLimits struct {
	cpus, memoryMiB, pids int
}

func (c ContainerConfig) resourceLimits() resourceLimits {
	return resourceLimits{cpus: c.CPUs, memoryMiB: c.MemoryMiB, pids: c.Pids}
}

func (limits resourceLimits) args() []string {
	memory := strconv.Itoa(limits.memoryMiB) + "m"
	return []string{"--cpus", strconv.Itoa(limits.cpus), "--memory", memory, "--memory-swap", memory,
		"--pids-limit", strconv.Itoa(limits.pids)}
}

type legacyLimitTracker struct {
	mu      sync.Mutex
	applied map[legacyContainerKey]resourceLimits
}

func (t *legacyLimitTracker) matches(key legacyContainerKey, limits resourceLimits) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	current, ok := t.applied[key]
	return ok && current == limits
}

func (t *legacyLimitTracker) remember(key legacyContainerKey, limits resourceLimits) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.applied == nil {
		t.applied = make(map[legacyContainerKey]resourceLimits)
	}
	if _, exists := t.applied[key]; !exists && len(t.applied) == maxTrackedLegacyContainers {
		// A miss only repeats the idempotent Docker update, so any entry can be evicted.
		for evicted := range t.applied {
			delete(t.applied, evicted)
			break
		}
	}
	t.applied[key] = limits
}

// Docker can update resource limits in place. The user and capabilities take
// effect when a legacy container is explicitly recreated.
func (p *Provider) updateLegacyLimits(ctx context.Context, ws *workspace, id string) error {
	key := legacyContainerKey{connection: p.identity, id: id}
	limits := p.container.resourceLimits()
	if p.projects.limits.matches(key, limits) {
		return nil
	}
	args := append([]string{"update"}, limits.args()...)
	if err := ws.docker(ctx, append(args, ws.name)...); err != nil {
		return err
	}
	p.projects.limits.remember(key, limits)
	return nil
}
