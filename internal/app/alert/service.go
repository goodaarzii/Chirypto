package alert

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/market"
)

type Service struct {
	repository Repository
	assets     AssetValidator
	now        func() time.Time
}

func NewService(repository Repository, assets AssetValidator, now func() time.Time) (*Service, error) {
	if repository == nil || assets == nil || now == nil {
		return nil, errors.New("alert service dependencies are required")
	}
	return &Service{repository: repository, assets: assets, now: now}, nil
}

func (s *Service) List(ctx context.Context, ownerID uuid.UUID, limit, offset int32) ([]Rule, int64, error) {
	if s == nil || ctx == nil || ownerID == uuid.Nil || limit < 1 || limit > MaximumPageSize || offset < 0 || offset > MaximumPageOffset {
		return nil, 0, ErrInvalidInput
	}
	rules, total, err := s.repository.List(ctx, ownerID, limit, offset)
	if err != nil {
		return nil, 0, repositoryFailure("list alert rules", err)
	}
	return rules, total, nil
}

func (s *Service) ListTriggerHistory(ctx context.Context, ownerID, ruleID uuid.UUID, limit, offset int32) ([]TriggerHistoryEntry, int64, error) {
	if s == nil || ctx == nil || ownerID == uuid.Nil || ruleID == uuid.Nil || limit < 1 || limit > MaximumPageSize ||
		offset < 0 || offset > MaximumPageOffset {
		return nil, 0, ErrInvalidInput
	}
	entries, total, err := s.repository.ListTriggerHistory(ctx, ownerID, ruleID, limit, offset)
	if err != nil {
		return nil, 0, repositoryFailure("list alert trigger history", err)
	}
	return entries, total, nil
}

func (s *Service) Create(ctx context.Context, ownerID, idempotencyKey uuid.UUID, input RuleInput) (Rule, error) {
	if s == nil || ctx == nil || ownerID == uuid.Nil || input.AssetID == uuid.Nil ||
		idempotencyKey.Version() != 4 || idempotencyKey.Variant() != uuid.RFC4122 {
		return Rule{}, ErrInvalidInput
	}
	input, err := normalizeInput(input)
	if err != nil {
		return Rule{}, err
	}
	if existing, found, err := s.repository.FindByIdempotencyKey(ctx, ownerID, idempotencyKey, input); err != nil {
		return Rule{}, repositoryFailure("look up alert create idempotency key", err)
	} else if found {
		return existing, nil
	}
	exists, err := s.assets.AssetExists(ctx, input.AssetID.String())
	if err != nil {
		return Rule{}, repositoryFailure("validate alert asset", err)
	}
	if !exists {
		return Rule{}, ErrAssetNotFound
	}
	rule, err := s.repository.Create(ctx, ownerID, idempotencyKey, input, s.now().UTC())
	if err != nil {
		return Rule{}, repositoryFailure("create alert rule", err)
	}
	return rule, nil
}

func (s *Service) Update(ctx context.Context, ownerID, ruleID uuid.UUID, input RuleInput) (Rule, bool, error) {
	if s == nil || ctx == nil || ownerID == uuid.Nil || ruleID == uuid.Nil {
		return Rule{}, false, ErrInvalidInput
	}
	if input.CooldownSeconds == 0 {
		return Rule{}, false, ErrInvalidInput
	}
	input.AssetID = uuid.Nil
	input, err := normalizeInput(input)
	if err != nil {
		return Rule{}, false, err
	}
	rule, changed, err := s.repository.Update(ctx, ownerID, ruleID, input, s.now().UTC())
	if err != nil {
		return Rule{}, false, repositoryFailure("update alert rule", err)
	}
	return rule, changed, nil
}

func (s *Service) Delete(ctx context.Context, ownerID, ruleID uuid.UUID) (bool, error) {
	if s == nil || ctx == nil || ownerID == uuid.Nil || ruleID == uuid.Nil {
		return false, ErrInvalidInput
	}
	deleted, err := s.repository.Delete(ctx, ownerID, ruleID, s.now().UTC())
	if err != nil {
		return false, repositoryFailure("delete alert rule", err)
	}
	return deleted, nil
}

func normalizeInput(input RuleInput) (RuleInput, error) {
	if !input.Type.Valid() {
		return RuleInput{}, ErrInvalidInput
	}
	threshold, err := market.ParseDecimal(input.Threshold)
	value, ok := new(big.Rat).SetString(string(threshold))
	if err != nil || !ok || value.Sign() <= 0 {
		return RuleInput{}, ErrInvalidInput
	}
	if input.CooldownSeconds == 0 {
		input.CooldownSeconds = DefaultCooldownSeconds
	}
	if input.CooldownSeconds < MinimumCooldownSeconds || input.CooldownSeconds > MaximumCooldownSeconds {
		return RuleInput{}, ErrInvalidInput
	}
	input.Threshold = string(threshold)
	return input, nil
}

func repositoryFailure(operation string, err error) error {
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrLimitReached) || errors.Is(err, ErrIdempotencyConflict) {
		return err
	}
	return fmt.Errorf("%s: %w", operation, errors.Join(ErrUnavailable, err))
}
