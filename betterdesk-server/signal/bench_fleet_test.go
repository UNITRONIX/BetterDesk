// End-to-end benchmarks for the signal request path.
//
// The peer-map benchmarks answer "is the lookup faster". These answer the
// question that actually matters: when an operator starts a session, how much
// CPU does the signal server spend on the PunchHole/RequestRelay round trip for
// a fleet of a given size? Both handlers run in the single UDP read loop, so
// this cost is the ceiling on how many sessions the server can start per second.
//
// Every scenario asserts that the request was authorised and answered. Without
// that guard a change could "improve" the numbers by falling into an early
// rejection path, which would be a measurement of nothing.
//
// Run:
//
//	go test ./signal -run XXX -bench SignalFleet -benchmem
package signal

import (
	"fmt"
	"io"
	"log"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/peer"
	pb "github.com/unitronix/betterdesk-server/proto"
)

// fleetSizes covers a small managed deployment and an instance carrying the
// upper end of what one BetterDesk signal process is expected to hold.
var fleetSizes = []int{1000, 5000}

// newFleetSignalServer builds a running signal server with `fleet` online UDP
// peers, backed by a real SQLite database so the ban and target lookups on the
// hot path cost what they cost in production.
func newFleetSignalServer(tb testing.TB, fleet int) *Server {
	tb.Helper()

	// The signal path logs per request; keep the benchmark output readable.
	prevOut := log.Writer()
	log.SetOutput(io.Discard)
	tb.Cleanup(func() { log.SetOutput(prevOut) })

	database, err := db.OpenSQLite(filepath.Join(tb.TempDir(), "fleet-signal.db"))
	if err != nil {
		tb.Fatalf("OpenSQLite: %v", err)
	}
	if err := database.Migrate(); err != nil {
		tb.Fatalf("Migrate: %v", err)
	}
	tb.Cleanup(func() { database.Close() })

	cfg := config.DefaultConfig()
	cfg.EnrollmentMode = config.EnrollmentModeOpen
	// relay_only keeps the PunchHole response synchronous. In p2p_first mode the
	// handler defers the initiator's response until the target answers (or a
	// 2 s fallback timer fires), which would make the benchmark measure timers
	// instead of CPU. The authorisation and target lookups that this benchmark
	// is about run identically in both modes, before the deferral.
	cfg.AlwaysUseRelay = true
	cfg.P2PFirst = false
	cfg.RelayServers = "relay.example.com"
	cfg.RelayPort = 21117
	srv := New(cfg, nil, database)

	now := time.Now()
	for i := 0; i < fleet; i++ {
		ip := fleetIP(i)
		port := fleetPort(i)
		id := fleetID(i)
		srv.peers.Put(&peer.Entry{
			ID:              id,
			IP:              net.JoinHostPort(ip.String(), fmt.Sprint(port)),
			UDPAddr:         &net.UDPAddr{IP: ip, Port: port},
			ConnType:        peer.ConnUDP,
			Serial:          int32(i),
			LastReg:         now,
			FirstSeen:       now,
			StatusTier:      peer.StatusOnline,
			LastStatusCheck: now,
		})
		if err := database.UpsertPeer(&db.Peer{ID: id, Status: "ONLINE", IP: ip.String()}); err != nil {
			tb.Fatalf("UpsertPeer %s: %v", id, err)
		}
	}
	return srv
}

func fleetID(i int) string { return fmt.Sprintf("FLEET%06d", i) }

func fleetIP(i int) net.IP {
	return net.ParseIP(fmt.Sprintf("10.%d.%d.%d", (i>>16)&0xff, (i>>8)&0xff, i&0xff))
}

func fleetPort(i int) int { return 20000 + i%2000 }

// fleetScenario registers an initiator and a target in the seeded fleet and
// verifies once that the initiator would be authorised, so the benchmark is
// pinned to the accepted path rather than a silent rejection.
func fleetScenario(tb testing.TB, srv *Server, fleet int) (initiator *net.UDPAddr, targetID string) {
	tb.Helper()
	initIdx := fleet / 2
	targetIdx := fleet - 1
	initiator = &net.UDPAddr{IP: fleetIP(initIdx), Port: fleetPort(initIdx)}
	targetID = fleetID(targetIdx)

	if _, ok := srv.requireAuthorizedInitiator(initiator, targetID, "", 0); !ok {
		tb.Fatalf("scenario is not on the authorised path: initiator %s rejected for target %s", initiator, targetID)
	}
	return initiator, targetID
}

// BenchmarkSignalFleetPunchHole measures a complete PunchHoleRequest: initiator
// authorisation, target lookup, relay selection and the outbound response.
func BenchmarkSignalFleetPunchHole(b *testing.B) {
	for _, fleet := range fleetSizes {
		b.Run(fmt.Sprintf("peers=%d", fleet), func(b *testing.B) {
			srv := newFleetSignalServer(b, fleet)
			initiator, targetID := fleetScenario(b, srv, fleet)

			req := &pb.PunchHoleRequest{
				Id:      targetID,
				NatType: pb.NatType_SYMMETRIC,
				Version: "1.2.6",
			}

			// In relay_only mode an authorised punch is answered by forwarding a
			// RequestRelay to the target, so the guard is "the request reached the
			// target", not "a particular message type was produced".
			targetAddr := net.JoinHostPort(fleetIP(fleet-1).String(), fmt.Sprint(fleetPort(fleet-1)))
			var dispatched int
			srv.udpSink = func(_ *pb.RendezvousMessage, addr *net.UDPAddr) {
				if addr != nil && addr.String() == targetAddr {
					dispatched++
				}
			}
			b.Cleanup(func() { srv.udpSink = nil })

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				dispatched = 0
				srv.handlePunchHoleRequest(req, initiator)
				if dispatched == 0 {
					b.Fatalf("request was not routed to the target %s", targetAddr)
				}
			}
		})
	}
}

// BenchmarkSignalFleetRequestRelay measures a complete RequestRelay: the same
// authorisation work plus relay ticket creation, which is what an operator run
// over a relayed (non direct) session does.
func BenchmarkSignalFleetRequestRelay(b *testing.B) {
	for _, fleet := range fleetSizes {
		b.Run(fmt.Sprintf("peers=%d", fleet), func(b *testing.B) {
			srv := newFleetSignalServer(b, fleet)
			initiator, targetID := fleetScenario(b, srv, fleet)

			// Guard: the initiator must receive a RelayResponse.
			dispatched := 0
			srv.udpSink = func(msg *pb.RendezvousMessage, _ *net.UDPAddr) {
				if msg.GetRelayResponse() != nil {
					dispatched++
				}
			}
			b.Cleanup(func() { srv.udpSink = nil })

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				req := &pb.RequestRelay{
					Id:          targetID,
					Uuid:        fmt.Sprintf("bench-relay-uuid-%d", i),
					RelayServer: "relay.example.com",
					Secure:      true,
				}
				dispatched = 0
				srv.handleRequestRelay(req, initiator)
				if dispatched == 0 {
					b.Fatal("no RelayResponse was produced for the initiator")
				}
			}
		})
	}
}
