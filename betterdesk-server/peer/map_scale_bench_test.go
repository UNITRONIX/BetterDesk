// Scale benchmarks for the peer map.
//
// The rest of the suite (and bench/api_bench_test.go) exercises 500 peers,
// which is below the point where the O(n) lookups and the single map lock
// start to matter. These benchmarks pin the scale at 10 000 peers — a size a
// single BetterDesk instance is expected to carry — so a change to the lookup
// strategy can be judged by a number instead of an argument.
//
// Run:
//
//	go test ./peer -run XXX -bench Scale -benchmem
package peer

import (
	"fmt"
	"net"
	"testing"
	"time"
)

const scalePeers = 10_000

// newScaleMap builds a map of n UDP peers spread over distinct public IPs,
// mimicking a fleet of hosts behind their own NATs.
func newScaleMap(n int) *Map {
	m := NewMap()
	now := time.Now()
	for i := 0; i < n; i++ {
		ip := fmt.Sprintf("10.%d.%d.%d", (i>>16)&0xff, (i>>8)&0xff, i&0xff)
		addr := &net.UDPAddr{IP: net.ParseIP(ip), Port: 20000 + i%2000}
		m.Put(&Entry{
			ID:       fmt.Sprintf("PEER%07d", i),
			IP:       addr.String(),
			UDPAddr:  addr,
			ConnType: ConnUDP,
			LastReg:  now,
			FirstSeen: now,
		})
	}
	return m
}

// newScaleWSMap builds a map of n WebSocket peers, each bound to its own
// connection object, to exercise the connection-keyed heartbeat lookup.
func newScaleWSMap(n int) *Map {
	m := NewMap()
	now := time.Now()
	for i := 0; i < n; i++ {
		ip := fmt.Sprintf("172.16.%d.%d", (i>>8)&0xff, i&0xff)
		addr := &net.UDPAddr{IP: net.ParseIP(ip), Port: 20000 + i%2000}
		m.Put(&Entry{
			ID:       fmt.Sprintf("WSPEER%06d", i),
			IP:       addr.String(),
			ConnType: ConnWS,
			WSConn:   &struct{ id int }{id: i},
			LastReg:  now,
			FirstSeen: now,
		})
	}
	return m
}

func scaleTargetAddr(i int) net.IP {
	return net.ParseIP(fmt.Sprintf("10.%d.%d.%d", (i>>16)&0xff, (i>>8)&0xff, i&0xff))
}

// BenchmarkScaleFindByIP measures the initiator-authorization lookup that runs
// on every PunchHole/RequestRelay. Today it is a full scan of the map.
func BenchmarkScaleFindByIP(b *testing.B) {
	m := newScaleMap(scalePeers)
	ip := scaleTargetAddr(scalePeers / 2)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if m.FindByIP(ip) == nil {
			b.Fatal("peer not found")
		}
	}
}

// BenchmarkScaleFindByIPMiss measures the same scan for an address that is not
// in the map — the worst case, since a full scan is always required.
func BenchmarkScaleFindByIPMiss(b *testing.B) {
	m := newScaleMap(scalePeers)
	ip := net.ParseIP("203.0.113.7")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if e := m.FindByIP(ip); e != nil {
			b.Fatalf("unexpected match: %s", e.ID)
		}
	}
}

// BenchmarkScaleFindByAddr measures the exact ip:port authorisation lookup,
// which currently re-parses every entry's address on each call.
func BenchmarkScaleFindByAddr(b *testing.B) {
	m := newScaleMap(scalePeers)
	i := scalePeers / 2
	addr := &net.UDPAddr{IP: scaleTargetAddr(i), Port: 20000 + i%2000}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if m.FindByAddr(addr) == nil {
			b.Fatal("peer not found")
		}
	}
}

// BenchmarkScaleCountByIP measures the ambiguity check that guards same-NAT
// initiator authorization.
func BenchmarkScaleCountByIP(b *testing.B) {
	m := newScaleMap(scalePeers)
	ip := scaleTargetAddr(scalePeers / 2)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if n := m.CountByIP(ip); n != 1 {
			b.Fatalf("want 1, got %d", n)
		}
	}
}

// BenchmarkScaleHeartbeatParallel measures concurrent heartbeats, the single
// most frequent write on the map. With one mutex for the whole map, writers
// serialise; the ns/op number is the cost of the lock, not of the work.
func BenchmarkScaleHeartbeatParallel(b *testing.B) {
	m := newScaleMap(scalePeers)
	addr := &net.UDPAddr{IP: scaleTargetAddr(0), Port: 20000}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		id := "PEER0000000"
		for pb.Next() {
			if !m.UpdateHeartbeat(id, addr, 1) {
				b.Fatal("peer not found")
			}
		}
	})
}

// BenchmarkScaleGetAllSnapshots measures the read that the console polls. It
// holds the map read lock for the whole iteration and allocates one Snapshot
// per peer, so a concurrent heartbeat writer must wait for the entire scan.
func BenchmarkScaleGetAllSnapshots(b *testing.B) {
	m := newScaleMap(scalePeers)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if got := len(m.GetAllSnapshots(2, 4)); got != scalePeers {
			b.Fatalf("want %d snapshots, got %d", scalePeers, got)
		}
	}
}

// BenchmarkScaleTouchWSHeartbeat measures the connection-keyed heartbeat used
// by WebSocket peers, which scans the whole map for a matching connection.
func BenchmarkScaleTouchWSHeartbeat(b *testing.B) {
	m := newScaleWSMap(scalePeers)
	var target interface{}
	m.ForEach(func(e *Entry) {
		if e.ID == fmt.Sprintf("WSPEER%06d", scalePeers/2) {
			target = e.WSConn
		}
	})
	if target == nil {
		b.Fatal("target connection not found")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !m.TouchWSHeartbeat(target) {
			b.Fatal("peer not found")
		}
	}
}

// BenchmarkScaleOnlineStates measures the batched presence lookup used by
// OnlineRequest, one entry per requested peer.
func BenchmarkScaleScaleOnlineStates(b *testing.B) {
	m := newScaleMap(scalePeers)
	ids := make([]string, 0, scalePeers)
	for i := 0; i < scalePeers; i++ {
		ids = append(ids, fmt.Sprintf("PEER%07d", i))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		states := m.OnlineStates(ids, time.Minute)
		if len(states) != (scalePeers+7)/8 {
			b.Fatalf("unexpected bitmask length: %d", len(states))
		}
	}
}
