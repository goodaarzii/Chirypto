package alert

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCreateValidatesRuleAndAppliesDefaultCooldown(t *testing.T) {
	ownerID := uuid.New()
	assetID := uuid.New()
	repository := &fakeRepository{}
	service, err := NewService(repository, fakeAssetValidator{exists: true}, func() time.Time {
		return time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	})
	if err != nil {
		t.Fatal(err)
	}

	rule, err := service.Create(context.Background(), ownerID, uuid.New(), RuleInput{
		AssetID: assetID, Type: PriceAbove, Threshold: "123.4500",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rule.AssetID != assetID || rule.Type != PriceAbove || rule.Threshold != "123.4500" || rule.CooldownSeconds != DefaultCooldownSeconds {
		t.Fatalf("created rule = %+v", rule)
	}
}

func TestCreateRejectsInvalidRulesBeforePersistence(t *testing.T) {
	tests := []struct {
		name  string
		input RuleInput
	}{
		{name: "unknown type", input: RuleInput{AssetID: uuid.New(), Type: "unknown", Threshold: "1"}},
		{name: "invalid decimal", input: RuleInput{AssetID: uuid.New(), Type: PriceAbove, Threshold: "1e3"}},
		{name: "zero threshold", input: RuleInput{AssetID: uuid.New(), Type: PriceAbove, Threshold: "0"}},
		{name: "negative threshold", input: RuleInput{AssetID: uuid.New(), Type: PercentUp, Threshold: "-1"}},
		{name: "cooldown below minimum", input: RuleInput{AssetID: uuid.New(), Type: PriceBelow, Threshold: "1", CooldownSeconds: MinimumCooldownSeconds - 1}},
		{name: "cooldown above maximum", input: RuleInput{AssetID: uuid.New(), Type: PriceBelow, Threshold: "1", CooldownSeconds: MaximumCooldownSeconds + 1}},
		{name: "missing asset ID", input: RuleInput{Type: PriceAbove, Threshold: "1"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repository := &fakeRepository{}
			service, err := NewService(repository, fakeAssetValidator{exists: true}, time.Now)
			if err != nil {
				t.Fatal(err)
			}
			_, err = service.Create(context.Background(), uuid.New(), uuid.New(), test.input)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("error = %v, want invalid input", err)
			}
			if repository.createCalls != 0 {
				t.Fatalf("repository create calls = %d, want 0", repository.createCalls)
			}
		})
	}
}

func TestCreateRejectsUnknownAssetAndPropagatesDependencyFailure(t *testing.T) {
	for _, test := range []struct {
		name      string
		validator fakeAssetValidator
		want      error
	}{
		{name: "unknown", validator: fakeAssetValidator{}, want: ErrAssetNotFound},
		{name: "unavailable", validator: fakeAssetValidator{err: errors.New("backend detail")}, want: ErrUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			repository := &fakeRepository{}
			service, err := NewService(repository, test.validator, time.Now)
			if err != nil {
				t.Fatal(err)
			}
			_, err = service.Create(context.Background(), uuid.New(), uuid.New(), RuleInput{
				AssetID: uuid.New(), Type: PriceBelow, Threshold: "1",
			})
			if !errors.Is(err, test.want) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}
			if repository.createCalls != 0 {
				t.Fatalf("repository create calls = %d, want 0", repository.createCalls)
			}
		})
	}
}

func TestCreateRequiresUUIDv4IdempotencyKey(t *testing.T) {
	service, err := NewService(&fakeRepository{}, fakeAssetValidator{exists: true}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	key := uuid.NewSHA1(uuid.NameSpaceDNS, []byte("not-v4"))
	_, err = service.Create(context.Background(), uuid.New(), key, RuleInput{
		AssetID: uuid.New(), Type: PriceAbove, Threshold: "1",
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("error = %v, want invalid input", err)
	}
}

func TestCreateReturnsIdempotentRuleBeforeAssetValidation(t *testing.T) {
	ownerID, key, assetID := uuid.New(), uuid.New(), uuid.New()
	now := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	rule := Rule{
		ID: uuid.New(), OwnerID: ownerID, AssetID: assetID, Type: PriceAbove, Threshold: "1",
		QuoteCurrency: "USD", CooldownSeconds: DefaultCooldownSeconds, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}
	assetCalls := 0
	repository := &fakeRepository{idempotentRule: &rule}
	service, err := NewService(repository, fakeAssetValidator{exists: true, calls: &assetCalls}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Create(context.Background(), ownerID, key, RuleInput{
		AssetID: assetID, Type: PriceAbove, Threshold: "1",
	})
	if err != nil || result.ID != rule.ID || assetCalls != 0 || repository.createCalls != 0 {
		t.Fatalf("idempotent result=%+v error=%v asset calls=%d repository creates=%d", result, err, assetCalls, repository.createCalls)
	}
}

func TestListBoundsPagination(t *testing.T) {
	service, err := NewService(&fakeRepository{}, fakeAssetValidator{exists: true}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range [][2]int32{{0, 0}, {MaximumPageSize + 1, 0}, {1, -1}, {1, MaximumPageOffset + 1}} {
		if _, _, err := service.List(context.Background(), uuid.New(), page[0], page[1]); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("List(%d, %d) error = %v, want invalid input", page[0], page[1], err)
		}
	}
}

func TestUpdateRequiresAnExplicitValidCooldown(t *testing.T) {
	repository := &fakeRepository{}
	service, err := NewService(repository, fakeAssetValidator{exists: true}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	for _, cooldown := range []int32{0, MinimumCooldownSeconds - 1, MaximumCooldownSeconds + 1} {
		if _, _, err := service.Update(context.Background(), uuid.New(), uuid.New(), RuleInput{
			Type: PriceAbove, Threshold: "1", CooldownSeconds: cooldown,
		}); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("update cooldown %d error=%v, want invalid input", cooldown, err)
		}
	}
	if repository.updateCalls != 0 {
		t.Fatalf("repository update calls=%d, want 0", repository.updateCalls)
	}
}

type fakeAssetValidator struct {
	exists bool
	err    error
	calls  *int
}

func (f fakeAssetValidator) AssetExists(context.Context, string) (bool, error) {
	if f.calls != nil {
		*f.calls++
	}
	return f.exists, f.err
}

type fakeRepository struct {
	createCalls    int
	updateCalls    int
	idempotentRule *Rule
}

func (f *fakeRepository) List(context.Context, uuid.UUID, int32, int32) ([]Rule, int64, error) {
	return []Rule{}, 0, nil
}

func (f *fakeRepository) FindByIdempotencyKey(context.Context, uuid.UUID, uuid.UUID, RuleInput) (Rule, bool, error) {
	if f.idempotentRule == nil {
		return Rule{}, false, nil
	}
	return *f.idempotentRule, true, nil
}

func (f *fakeRepository) ListTriggerHistory(context.Context, uuid.UUID, uuid.UUID, int32, int32) ([]TriggerHistoryEntry, int64, error) {
	return []TriggerHistoryEntry{}, 0, nil
}

func (f *fakeRepository) ApplyWorkerEvent(context.Context, AlertWorkerEvent, [32]byte, time.Time) error {
	return nil
}

func (f *fakeRepository) Create(_ context.Context, ownerID, _ uuid.UUID, input RuleInput, now time.Time) (Rule, error) {
	f.createCalls++
	return Rule{
		ID: uuid.New(), OwnerID: ownerID, AssetID: input.AssetID, Type: input.Type, Threshold: input.Threshold,
		QuoteCurrency: "USD", CooldownSeconds: input.CooldownSeconds, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}, nil
}

func (f *fakeRepository) Update(context.Context, uuid.UUID, uuid.UUID, RuleInput, time.Time) (Rule, bool, error) {
	f.updateCalls++
	return Rule{}, false, nil
}

func (f *fakeRepository) Delete(context.Context, uuid.UUID, uuid.UUID, time.Time) (bool, error) {
	return false, nil
}
