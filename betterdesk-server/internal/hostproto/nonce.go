package hostproto

import (
	"container/list"
	"sync"
)

// NonceSet is a bounded FIFO of seen nonces: an envelope that arrives twice is
// rejected even inside the timestamp window. The bound keeps the daemon's
// memory flat under flooding; eviction only opens a window a full 60 s
// (re-checks of ancient stamps fail on the timestamp first).
type NonceSet struct {
	mu    sync.Mutex
	max   int
	order *list.List
	seen  map[string]*list.Element
}

func NewNonceSet(max int) *NonceSet {
	return &NonceSet{max: max, order: list.New(), seen: make(map[string]*list.Element, max)}
}

// Add records a nonce and reports whether it was fresh.
func (n *NonceSet) Add(nonce string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if el, ok := n.seen[nonce]; ok {
		n.order.MoveToFront(el)
		return false
	}
	n.seen[nonce] = n.order.PushFront(nonce)
	for n.order.Len() > n.max {
		oldest := n.order.Back()
		n.order.Remove(oldest)
		delete(n.seen, oldest.Value.(string))
	}
	return true
}
