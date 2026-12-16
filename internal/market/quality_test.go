package market

import (
	"sync"
	"testing"
)

func TestQualityCountersAreConcurrentAndSnapshotIsIndependent(t *testing.T) {
	var counters QualityCounters
	const workers = 8
	const observationsPerWorker = 500
	var workersDone sync.WaitGroup
	workersDone.Add(workers)
	for worker := 0; worker < workers; worker++ {
		go func() {
			defer workersDone.Done()
			for observation := 0; observation < observationsPerWorker; observation++ {
				counters.RecordMarketDataRejected("fixture.v1", RejectionInvalidDecimal)
			}
		}()
	}
	workersDone.Wait()

	snapshot := counters.Snapshot()
	providerCounts := snapshot[ProviderID("fixture.v1")]
	want := uint64(workers * observationsPerWorker)
	if providerCounts[RejectionInvalidDecimal] != want {
		t.Fatalf("rejection count = %d, want %d", providerCounts[RejectionInvalidDecimal], want)
	}
	providerCounts[RejectionInvalidDecimal] = 0
	if got := counters.Snapshot()[ProviderID("fixture.v1")][RejectionInvalidDecimal]; got != want {
		t.Fatalf("mutating snapshot changed counter to %d, want %d", got, want)
	}
}

func TestCombineQualityObserversForwardsRejections(t *testing.T) {
	first := NewQualityCounters()
	second := NewQualityCounters()
	observer := CombineQualityObservers(first, nil, second)
	observer.RecordMarketDataRejected("fixture.v1", RejectionInvalidDecimal)

	for index, counters := range []*QualityCounters{first, second} {
		if got := counters.Snapshot()[ProviderID("fixture.v1")][RejectionInvalidDecimal]; got != 1 {
			t.Errorf("observer %d rejection count = %d, want 1", index, got)
		}
	}
}
