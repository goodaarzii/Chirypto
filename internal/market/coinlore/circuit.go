package coinlore

import (
	"errors"
	"sync"
	"time"
)

const (
	circuitFailureThreshold = 3
	circuitCooldown         = 30 * time.Second
)

// ErrCircuitOpen indicates that an outbound CoinLore call was rejected by the circuit breaker.
var ErrCircuitOpen = errors.New("CoinLore provider circuit is open")

// ProviderCircuitState is the adapter-local state of the CoinLore circuit breaker.
type ProviderCircuitState string

const (
	// ProviderCircuitClosed allows provider operations.
	ProviderCircuitClosed ProviderCircuitState = "closed"
	// ProviderCircuitOpen rejects provider operations until the cooldown expires.
	ProviderCircuitOpen ProviderCircuitState = "open"
	// ProviderCircuitHalfOpen allows one recovery probe.
	ProviderCircuitHalfOpen ProviderCircuitState = "half_open"
)

// ProviderHealth is a process-local snapshot of CoinLore circuit state.
type ProviderHealth struct {
	CircuitState        ProviderCircuitState `json:"circuit_state"`
	ConsecutiveFailures int                  `json:"consecutive_failures"`
	RetryAt             time.Time            `json:"retry_at,omitempty"`
}

type circuitBreaker struct {
	mu                  sync.Mutex
	consecutiveFailures int
	openedUntil         time.Time
	probeInFlight       bool
}

func (b *circuitBreaker) allow(now time.Time) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.openedUntil.IsZero() {
		return false, nil
	}
	if now.Before(b.openedUntil) || b.probeInFlight {
		return false, ErrCircuitOpen
	}
	b.probeInFlight = true
	return true, nil
}

func (b *circuitBreaker) complete(probe, succeeded bool, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if succeeded {
		b.consecutiveFailures = 0
		b.openedUntil = time.Time{}
		b.probeInFlight = false
		return
	}

	if probe {
		b.probeInFlight = false
	}
	if probe || b.consecutiveFailures+1 >= circuitFailureThreshold {
		b.consecutiveFailures = circuitFailureThreshold
		b.openedUntil = now.Add(circuitCooldown)
		return
	}
	b.consecutiveFailures++
}

func (b *circuitBreaker) abandon(probe bool) {
	if !probe {
		return
	}
	b.mu.Lock()
	b.probeInFlight = false
	b.mu.Unlock()
}

func (b *circuitBreaker) health(now time.Time) ProviderHealth {
	b.mu.Lock()
	defer b.mu.Unlock()

	health := ProviderHealth{CircuitState: ProviderCircuitClosed, ConsecutiveFailures: b.consecutiveFailures}
	if b.openedUntil.IsZero() {
		return health
	}
	if now.Before(b.openedUntil) {
		health.CircuitState = ProviderCircuitOpen
		health.RetryAt = b.openedUntil
		return health
	}
	health.CircuitState = ProviderCircuitHalfOpen
	return health
}
