package realtime

import (
	"errors"
	"sync"

	"github.com/google/uuid"
)

const (
	QuoteQueueCapacity         = 32
	maxControlPayloadBytes     = 16 << 10
	maxClientAssets            = 100
	maxClientSubscriptions     = 100
	maxRememberedQuoteEventIDs = 4096
)

type Hub struct {
	mu            sync.Mutex
	clients       map[*Client]struct{}
	recentEventID map[string]struct{}
	eventIDOrder  []string
	nextEventID   int
}

type Delivery struct {
	Payload []byte
	Quote   *QuoteUpdate
}

type Client struct {
	hub           *Hub
	outbound      chan Delivery
	done          chan struct{}
	subscriptions map[string][]string
	assetCounts   map[string]int
	closed        bool
	slow          bool
}

func NewHub() *Hub {
	return &Hub{
		clients:       make(map[*Client]struct{}),
		recentEventID: make(map[string]struct{}),
	}
}

func (h *Hub) Register() *Client {
	client := &Client{
		hub:           h,
		outbound:      make(chan Delivery, QuoteQueueCapacity),
		done:          make(chan struct{}),
		subscriptions: make(map[string][]string),
		assetCounts:   make(map[string]int),
	}
	h.mu.Lock()
	h.clients[client] = struct{}{}
	h.mu.Unlock()
	return client
}

func (h *Hub) Publish(quote QuoteUpdate) error {
	if h == nil {
		return errors.New("realtime hub is not initialized")
	}
	if err := quote.Validate(); err != nil {
		return errors.New("realtime quote update is invalid")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, exists := h.recentEventID[quote.EventID]; exists {
		return nil
	}
	h.rememberEventID(quote.EventID)
	key := assetKey(quote.AssetID, quote.QuoteCurrency)
	for client := range h.clients {
		if client.closed || client.assetCounts[key] == 0 {
			continue
		}
		update := quote
		select {
		case client.outbound <- Delivery{Quote: &update}:
		default:
			h.closeClient(client, true)
		}
	}
	return nil
}

func (c *Client) Subscribe(subscriptionID string, assetIDs []string, quoteCurrency string) bool {
	return c.subscribe(subscriptionID, assetIDs, quoteCurrency, nil)
}

func (c *Client) SubscribeAndSend(subscriptionID string, assetIDs []string, quoteCurrency string, payload []byte) bool {
	if len(payload) == 0 || len(payload) > maxControlPayloadBytes {
		return false
	}
	return c.subscribe(subscriptionID, assetIDs, quoteCurrency, payload)
}

func (c *Client) subscribe(subscriptionID string, assetIDs []string, quoteCurrency string, payload []byte) bool {
	if c == nil || c.hub == nil || len(assetIDs) == 0 || len(assetIDs) > maxClientAssets || quoteCurrency != "USD" {
		return false
	}
	subscriptionUUID, err := uuid.Parse(subscriptionID)
	if err != nil || subscriptionUUID == uuid.Nil || subscriptionUUID.String() != subscriptionID {
		return false
	}
	keys := make([]string, len(assetIDs))
	seen := make(map[string]struct{}, len(assetIDs))
	for index, assetID := range assetIDs {
		assetUUID, err := uuid.Parse(assetID)
		if err != nil || assetUUID == uuid.Nil || assetUUID.String() != assetID {
			return false
		}
		key := assetKey(assetID, quoteCurrency)
		if _, exists := seen[key]; exists {
			return false
		}
		seen[key] = struct{}{}
		keys[index] = key
	}
	h := c.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if c.closed || len(c.subscriptions) >= maxClientSubscriptions {
		return false
	}
	if _, exists := c.subscriptions[subscriptionID]; exists {
		return false
	}
	newAssetCount := 0
	for _, key := range keys {
		if c.assetCounts[key] == 0 {
			newAssetCount++
		}
	}
	if len(c.assetCounts)+newAssetCount > maxClientAssets {
		return false
	}
	c.subscriptions[subscriptionID] = keys
	for _, key := range keys {
		c.assetCounts[key]++
	}
	if payload != nil && !h.sendLocked(c, payload) {
		return false
	}
	return true
}

func (c *Client) Unsubscribe(subscriptionID string) bool {
	return c.unsubscribe(subscriptionID, nil)
}

func (c *Client) UnsubscribeAndSend(subscriptionID string, payload []byte) bool {
	if len(payload) == 0 || len(payload) > maxControlPayloadBytes {
		return false
	}
	return c.unsubscribe(subscriptionID, payload)
}

func (c *Client) unsubscribe(subscriptionID string, payload []byte) bool {
	if c == nil || c.hub == nil {
		return false
	}
	h := c.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if c.closed {
		return false
	}
	keys, exists := c.subscriptions[subscriptionID]
	if !exists {
		return false
	}
	delete(c.subscriptions, subscriptionID)
	for _, key := range keys {
		if c.assetCounts[key] <= 1 {
			delete(c.assetCounts, key)
		} else {
			c.assetCounts[key]--
		}
	}
	if payload != nil && !h.sendLocked(c, payload) {
		return false
	}
	return true
}

func (c *Client) Deliveries() <-chan Delivery {
	if c == nil {
		return nil
	}
	return c.outbound
}

func (c *Client) Send(payload []byte) bool {
	if c == nil || c.hub == nil || len(payload) == 0 || len(payload) > maxControlPayloadBytes {
		return false
	}
	h := c.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if c.closed {
		return false
	}
	return h.sendLocked(c, payload)
}

func (h *Hub) sendLocked(client *Client, payload []byte) bool {
	copyPayload := append([]byte(nil), payload...)
	select {
	case client.outbound <- Delivery{Payload: copyPayload}:
		return true
	default:
		h.closeClient(client, true)
		return false
	}
}

func (c *Client) Done() <-chan struct{} {
	if c == nil {
		return nil
	}
	return c.done
}

func (c *Client) Close() {
	if c == nil || c.hub == nil {
		return
	}
	c.hub.mu.Lock()
	c.hub.closeClient(c, false)
	c.hub.mu.Unlock()
}

func (c *Client) CloseSlow() {
	if c == nil || c.hub == nil {
		return
	}
	c.hub.mu.Lock()
	c.hub.closeClient(c, true)
	c.hub.mu.Unlock()
}

func (c *Client) IsSlow() bool {
	if c == nil || c.hub == nil {
		return false
	}
	c.hub.mu.Lock()
	defer c.hub.mu.Unlock()
	return c.slow
}

func (h *Hub) rememberEventID(eventID string) {
	if len(h.eventIDOrder) < maxRememberedQuoteEventIDs {
		h.eventIDOrder = append(h.eventIDOrder, eventID)
	} else {
		oldest := h.eventIDOrder[h.nextEventID]
		delete(h.recentEventID, oldest)
		h.eventIDOrder[h.nextEventID] = eventID
		h.nextEventID = (h.nextEventID + 1) % maxRememberedQuoteEventIDs
	}
	h.recentEventID[eventID] = struct{}{}
}

func (h *Hub) closeClient(client *Client, slow bool) {
	if client.closed {
		return
	}
	client.closed = true
	client.slow = slow
	delete(h.clients, client)
	close(client.done)
}

func assetKey(assetID, quoteCurrency string) string {
	return assetID + "\x00" + quoteCurrency
}
