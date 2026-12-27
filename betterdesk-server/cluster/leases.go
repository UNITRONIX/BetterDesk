package cluster

import (
	"context"
	"log"
	"time"

	"github.com/unitronix/betterdesk-server/db"
)

// RunIfLeader runs fn only while this instance holds the named cluster lease.
// The lease is renewed on the database clock; losing it cancels fn's context
// and re-enters acquire. On a single-node deployment callers can pass a nil
// store to run fn directly.
func RunIfLeader(ctx context.Context, store db.ClusterStore, name, owner string, ttl time.Duration, fn func(context.Context)) {
	if store == nil || owner == "" {
		fn(ctx)
		return
	}
	if ttl <= 0 {
		ttl = 15 * time.Second
	}
	renewEvery := ttl / 3
	if renewEvery < time.Second {
		renewEvery = time.Second
	}
	for ctx.Err() == nil {
		_, acquired, err := store.AcquireClusterLease(name, owner, ttl)
		if err != nil {
			log.Printf("cluster: lease %s acquire failed: %v", name, err)
		}
		if err != nil || !acquired {
			select {
			case <-ctx.Done():
				return
			case <-time.After(renewEvery):
				continue
			}
		}
		log.Printf("cluster: acquired lease %s as %s", name, owner)
		leaderCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			fn(leaderCtx)
		}()
		ticker := time.NewTicker(renewEvery)
		held := true
		for held {
			select {
			case <-ctx.Done():
				held = false
			case <-ticker.C:
				_, ok, err := store.RenewClusterLease(name, owner, ttl)
				if err != nil || !ok {
					log.Printf("cluster: lost lease %s (err=%v)", name, err)
					held = false
				}
			}
		}
		ticker.Stop()
		cancel()
		<-done
		_ = store.ReleaseClusterLease(name, owner)
		if ctx.Err() != nil {
			return
		}
	}
}
