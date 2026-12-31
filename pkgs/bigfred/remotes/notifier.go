package remotes

import (
	"context"
	"sync"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
)

// LocoStateNotifier fans locomotive state updates to registered observers.
type LocoStateNotifier struct {
	mu   sync.RWMutex
	obs  []LocoStateObserver
}

// NewLocoStateNotifier returns an empty observer registry.
func NewLocoStateNotifier() *LocoStateNotifier {
	return &LocoStateNotifier{}
}

// Register adds an observer. The same observer is not registered twice.
func (n *LocoStateNotifier) Register(obs LocoStateObserver) {
	if n == nil || obs == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, existing := range n.obs {
		if existing == obs {
			return
		}
	}
	n.obs = append(n.obs, obs)
}

// Notify delivers one snapshot to every registered observer. originClientKey
// is the commanding handset's client key (or "" for non-handset origins).
func (n *LocoStateNotifier) Notify(ctx context.Context, snap contract.LocoStateWire, originClientKey string) {
	if n == nil {
		return
	}
	for _, obs := range n.snapshot() {
		obs.OnLocoStateChanged(ctx, snap, originClientKey)
	}
}

// NotifyRadioStop tells every registered observer that implements
// RadioStopObserver about a Radio Stop.
func (n *LocoStateNotifier) NotifyRadioStop(ctx context.Context) {
	if n == nil {
		return
	}
	for _, obs := range n.snapshot() {
		if rs, ok := obs.(RadioStopObserver); ok {
			rs.OnRadioStop(ctx)
		}
	}
}

func (n *LocoStateNotifier) snapshot() []LocoStateObserver {
	n.mu.RLock()
	defer n.mu.RUnlock()
	out := make([]LocoStateObserver, len(n.obs))
	copy(out, n.obs)
	return out
}

// AnyRegistered reports whether any inbound gateway observer is connected.
func (n *LocoStateNotifier) AnyRegistered() bool {
	if n == nil {
		return false
	}
	n.mu.RLock()
	defer n.mu.RUnlock()
	return len(n.obs) > 0
}
