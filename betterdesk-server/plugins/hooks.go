package plugins

// Event hooks: a plugin lists bus event types in its manifest and the server
// POSTs matching events to the plugin's URL. Delivery is best-effort (one
// attempt per event, bounded queue) and signed with the Webhooks v1 header
// format so an existing verifier works unchanged.

import (
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/unitronix/betterdesk-server/events"
	"github.com/unitronix/betterdesk-server/webhooks"
)

const (
	hookQueueSize = 256
	hookWorkers   = 2
	hookTimeout   = 10 * time.Second
	hookUserAgent = "BetterDesk-Plugin-Hooks/1"
)

type hookDelivery struct {
	binding hookBinding
	event   events.Event
}

// HookRunner delivers bus events to plugin hook URLs until Stop.
type HookRunner struct {
	bus      *events.Bus
	sub      *events.Subscriber
	cancel   context.CancelFunc
	stopOnce sync.Once
	wg       sync.WaitGroup
	client   *http.Client
}

// StartHooks subscribes to the bus and asynchronously POSTs matching events to
// each loaded plugin's hook URL. It returns nil when the registry has no hooks
// or no bus is available. Delivery is best-effort: there is no durable queue
// or retry (Webhooks v1 exists for delivery that must survive restarts).
func (r *Registry) StartHooks(ctx context.Context, bus *events.Bus) *HookRunner {
	if bus == nil || len(r.hooks) == 0 {
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	runner := &HookRunner{
		bus:    bus,
		sub:    bus.SubscribeReliable("", 1024),
		cancel: cancel,
		client: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	deliveries := make(chan hookDelivery, hookQueueSize)

	runner.wg.Add(1)
	go func() {
		defer runner.wg.Done()
		for evt := range runner.sub.Ch {
			for _, binding := range r.hooks {
				if !binding.matches(string(evt.Type)) {
					continue
				}
				select {
				case deliveries <- hookDelivery{binding: binding, event: evt}:
				default:
					log.Printf("[plugins] %s hook queue full; dropped event %s", binding.pluginID, evt.Type)
				}
			}
		}
	}()
	for i := 0; i < hookWorkers; i++ {
		runner.wg.Add(1)
		go func() {
			defer runner.wg.Done()
			for {
				select {
				case <-runCtx.Done():
					return
				case delivery := <-deliveries:
					runner.deliver(runCtx, delivery)
				}
			}
		}()
	}
	return runner
}

// Stop unsubscribes from the bus, cancels in-flight deliveries and waits for
// the workers. It is safe to call more than once.
func (h *HookRunner) Stop() {
	h.stopOnce.Do(func() {
		h.cancel()
		h.bus.Unsubscribe(h.sub)
		h.wg.Wait()
	})
}

func (h *HookRunner) deliver(runCtx context.Context, d hookDelivery) {
	data := d.event.Data
	if data == nil {
		data = map[string]string{}
	}
	at := d.event.Timestamp
	if at.IsZero() {
		at = time.Now()
	}
	_, body, err := webhooks.NewPayload(string(d.event.Type), data, at)
	if err != nil {
		log.Printf("[plugins] %s hook payload for %s: %v", d.binding.pluginID, d.event.Type, err)
		return
	}
	ctx, cancel := context.WithTimeout(runCtx, hookTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.binding.url, bytes.NewReader(body))
	if err != nil {
		log.Printf("[plugins] %s hook request for %s: %v", d.binding.pluginID, d.event.Type, err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", hookUserAgent)
	req.Header.Set("X-BetterDesk-Plugin", d.binding.pluginID)
	req.Header.Set("X-BetterDesk-Event", string(d.event.Type))
	req.Header.Set(webhooks.SignatureHeader, webhooks.Sign(d.binding.secret, body, time.Now()))

	resp, err := h.client.Do(req)
	if err != nil {
		if runCtx.Err() == nil {
			log.Printf("[plugins] %s hook %s -> %s failed: %v", d.binding.pluginID, d.event.Type, d.binding.host, err)
		}
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Printf("[plugins] %s hook %s -> %s returned HTTP %d", d.binding.pluginID, d.event.Type, d.binding.host, resp.StatusCode)
	}
}

func urlHost(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	return u.Host, nil
}
