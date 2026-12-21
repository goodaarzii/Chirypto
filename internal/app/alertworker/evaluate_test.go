package alertworker

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
	"github.com/goodaarzii/Chirypto/internal/market"
)

func TestPriceConditionsUseStrictExactDecimalComparisons(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name          string
		ruleType      appalert.RuleType
		threshold     string
		price         string
		wantCondition bool
	}{
		{name: "above", ruleType: appalert.PriceAbove, threshold: "1", price: "1.000000000000000001", wantCondition: true},
		{name: "above equality", ruleType: appalert.PriceAbove, threshold: "1.0000", price: "1", wantCondition: false},
		{name: "below", ruleType: appalert.PriceBelow, threshold: "1", price: "0.999999999999999999", wantCondition: true},
		{name: "below equality", ruleType: appalert.PriceBelow, threshold: "1", price: "1.000", wantCondition: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			quote := evaluationQuote(uuid.New(), test.price, now)
			results, err := NewRuleEvaluator().EvaluateQuote(quote, uuid.New(), []RuleEvaluationContext{{
				Rule: evaluationRule(quote.AssetID, test.ruleType, test.threshold, appalert.MinimumCooldownSeconds), ProviderID: quote.ProviderID,
			}}, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			if len(results) != 1 || !results[0].Evaluated || results[0].ConditionActive != test.wantCondition {
				t.Fatalf("evaluation=%+v, want condition=%t", results, test.wantCondition)
			}
			if results[0].Trigger != nil != test.wantCondition {
				t.Fatalf("trigger=%+v, want trigger=%t", results[0].Trigger, test.wantCondition)
			}
		})
	}
}

func TestPercentageConditionsUseCompletedSameProviderDailyClose(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name          string
		ruleType      appalert.RuleType
		threshold     string
		price         string
		wantChange    string
		wantCondition bool
	}{
		{name: "up", ruleType: appalert.PercentUp, threshold: "5", price: "105.5", wantChange: "5.50000000", wantCondition: true},
		{name: "up exact threshold", ruleType: appalert.PercentUp, threshold: "5", price: "105", wantChange: "5.00000000", wantCondition: true},
		{name: "down", ruleType: appalert.PercentDown, threshold: "5", price: "94.5", wantChange: "-5.50000000", wantCondition: true},
		{name: "down exact threshold", ruleType: appalert.PercentDown, threshold: "5", price: "95", wantChange: "-5.00000000", wantCondition: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			quote := evaluationQuote(uuid.New(), test.price, now)
			reference := evaluationCandle(quote.AssetID, quote.ProviderID, now.Add(-24*time.Hour), "100", market.FreshnessStale)
			results, err := NewRuleEvaluator().EvaluateQuote(quote, uuid.New(), []RuleEvaluationContext{{
				Rule: evaluationRule(quote.AssetID, test.ruleType, test.threshold, appalert.MinimumCooldownSeconds), ProviderID: quote.ProviderID,
			}}, &reference, now)
			if err != nil {
				t.Fatal(err)
			}
			if len(results) != 1 || !results[0].Evaluated || results[0].ConditionActive != test.wantCondition || results[0].Trigger == nil {
				t.Fatalf("evaluation=%+v, want percent trigger", results)
			}
			if results[0].Trigger.PercentChange != test.wantChange || results[0].Trigger.ReferenceClose != "100" ||
				results[0].Trigger.ReferenceProviderAssetID != reference.ProviderAssetID {
				t.Fatalf("percentage trigger=%+v, want change %q", results[0].Trigger, test.wantChange)
			}
		})
	}
}

func TestPercentageRulesSkipMissingFutureAndOtherProviderReferences(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	quote := evaluationQuote(uuid.New(), "110", now)
	rule := evaluationRule(quote.AssetID, appalert.PercentUp, "5", appalert.MinimumCooldownSeconds)
	for _, reference := range []*market.Candle{
		nil,
		func() *market.Candle {
			value := evaluationCandle(quote.AssetID, "coingecko", now.Add(-24*time.Hour), "100", market.FreshnessFresh)
			return &value
		}(),
		func() *market.Candle {
			value := evaluationCandle(quote.AssetID, quote.ProviderID, now.Add(time.Hour), "100", market.FreshnessFresh)
			return &value
		}(),
		func() *market.Candle {
			value := evaluationCandle(uuid.New(), quote.ProviderID, now.Add(-24*time.Hour), "100", market.FreshnessFresh)
			return &value
		}(),
	} {
		results, err := NewRuleEvaluator().EvaluateQuote(quote, uuid.New(), []RuleEvaluationContext{{Rule: rule, ProviderID: quote.ProviderID}}, reference, now)
		if err != nil {
			t.Fatal(err)
		}
		if len(results) != 1 || results[0].Evaluated || results[0].Trigger != nil {
			t.Fatalf("invalid reference result=%+v", results)
		}
	}
	staleQuote := quote
	staleQuote.Freshness = market.FreshnessStale
	reference := evaluationCandle(quote.AssetID, quote.ProviderID, now.Add(-24*time.Hour), "100", market.FreshnessStale)
	results, err := NewRuleEvaluator().EvaluateQuote(staleQuote, uuid.New(), []RuleEvaluationContext{{Rule: rule, ProviderID: quote.ProviderID}}, &reference, now)
	if err != nil || len(results) != 0 {
		t.Fatalf("stale quote results=%+v error=%v", results, err)
	}
}

func TestConditionWindowsLatchRearmAndApplyCooldown(t *testing.T) {
	startedAt := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	rule := evaluationRule(uuid.New(), appalert.PriceAbove, "10", appalert.MinimumCooldownSeconds)
	evaluator := NewRuleEvaluator()
	quote := evaluationQuote(rule.AssetID, "11", startedAt)
	first, err := evaluator.EvaluateQuote(quote, uuid.New(), []RuleEvaluationContext{{Rule: rule, ProviderID: quote.ProviderID}}, nil, startedAt)
	if err != nil || len(first) != 1 || first[0].Trigger == nil {
		t.Fatalf("first trigger=%+v error=%v", first, err)
	}
	lastTriggeredAt := *first[0].LastTriggeredAt
	latched, err := evaluator.EvaluateQuote(quote, uuid.New(), []RuleEvaluationContext{{
		Rule: rule, ProviderID: quote.ProviderID, StateRevision: rule.Revision,
		ConditionActive: first[0].ConditionActive, LastTriggeredAt: &lastTriggeredAt,
	}}, nil, startedAt.Add(10*time.Second))
	if err != nil || latched[0].Trigger != nil || !latched[0].ConditionActive {
		t.Fatalf("latched evaluation=%+v error=%v", latched, err)
	}

	below := quote
	below.Price = market.Decimal("9")
	rearmed, err := evaluator.EvaluateQuote(below, uuid.New(), []RuleEvaluationContext{{
		Rule: rule, ProviderID: quote.ProviderID, StateRevision: rule.Revision,
		ConditionActive: true, LastTriggeredAt: &lastTriggeredAt,
	}}, nil, startedAt.Add(20*time.Second))
	if err != nil || rearmed[0].ConditionActive || rearmed[0].Trigger != nil {
		t.Fatalf("rearm evaluation=%+v error=%v", rearmed, err)
	}
	withinCooldown, err := evaluator.EvaluateQuote(quote, uuid.New(), []RuleEvaluationContext{{
		Rule: rule, ProviderID: quote.ProviderID, StateRevision: rule.Revision,
		ConditionActive: rearmed[0].ConditionActive, LastTriggeredAt: rearmed[0].LastTriggeredAt,
	}}, nil, startedAt.Add(30*time.Second))
	if err != nil || withinCooldown[0].Trigger != nil || !withinCooldown[0].ConditionActive {
		t.Fatalf("cooldown evaluation=%+v error=%v", withinCooldown, err)
	}
	below.EventTime = startedAt.Add(61 * time.Second)
	below.ProcessedAt = below.EventTime
	below.ReceivedAt = below.EventTime
	_, err = evaluator.EvaluateQuote(below, uuid.New(), []RuleEvaluationContext{{
		Rule: rule, ProviderID: quote.ProviderID, StateRevision: rule.Revision,
		ConditionActive: withinCooldown[0].ConditionActive, LastTriggeredAt: withinCooldown[0].LastTriggeredAt,
	}}, nil, startedAt.Add(61*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	quote.EventTime = startedAt.Add(62 * time.Second)
	quote.ProcessedAt = quote.EventTime
	quote.ReceivedAt = quote.EventTime
	afterCooldown, err := evaluator.EvaluateQuote(quote, uuid.New(), []RuleEvaluationContext{{
		Rule: rule, ProviderID: quote.ProviderID, StateRevision: rule.Revision,
		ConditionActive: false, LastTriggeredAt: withinCooldown[0].LastTriggeredAt,
	}}, nil, startedAt.Add(62*time.Second))
	if err != nil || afterCooldown[0].Trigger == nil {
		t.Fatalf("post-cooldown evaluation=%+v error=%v", afterCooldown, err)
	}
}

func TestRuleConditionStateIsProviderScopedAndRevisionResetPreservesCooldown(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	rule := evaluationRule(uuid.New(), appalert.PriceAbove, "10", appalert.MinimumCooldownSeconds)
	quote := evaluationQuote(rule.AssetID, "11", now)
	state := RuleEvaluationContext{Rule: rule, ProviderID: "coingecko", ConditionActive: true, StateRevision: rule.Revision}
	if _, err := NewRuleEvaluator().EvaluateQuote(quote, uuid.New(), []RuleEvaluationContext{state}, nil, now); !errors.Is(err, ErrInvalidEvaluation) {
		t.Fatalf("cross-provider state error=%v, want invalid evaluation", err)
	}
	lastTriggeredAt := now.Add(-time.Minute)
	rule.Revision++
	state = RuleEvaluationContext{
		Rule: rule, ProviderID: quote.ProviderID, StateRevision: rule.Revision - 1,
		ConditionActive: true, LastTriggeredAt: &lastTriggeredAt,
	}
	result, err := NewRuleEvaluator().EvaluateQuote(quote, uuid.New(), []RuleEvaluationContext{state}, nil, now)
	if err != nil || len(result) != 1 || result[0].Trigger == nil {
		t.Fatalf("revision-reset evaluation=%+v error=%v", result, err)
	}
}

func evaluationRule(assetID uuid.UUID, ruleType appalert.RuleType, threshold string, cooldown int32) appalert.Rule {
	now := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	return appalert.Rule{
		ID: uuid.New(), OwnerID: uuid.New(), AssetID: assetID, Type: ruleType, Threshold: threshold,
		QuoteCurrency: "USD", CooldownSeconds: cooldown, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}
}

func evaluationQuote(assetID uuid.UUID, price string, eventTime time.Time) market.Quote {
	return market.Quote{
		AssetID: assetID, QuoteCurrency: "USD", Price: market.Decimal(price), ProviderID: "coinlore",
		EventTime: eventTime, ReceivedAt: eventTime, ProcessedAt: eventTime, Freshness: market.FreshnessFresh,
	}
}

func evaluationCandle(assetID uuid.UUID, providerID market.ProviderID, openTime time.Time, close string, freshness market.Freshness) market.Candle {
	closeTime := openTime.Add(24 * time.Hour)
	return market.Candle{
		AssetID: assetID, QuoteCurrency: "USD", Interval: market.CandleIntervalDaily,
		Open: market.Decimal("100"), High: market.Decimal("110"), Low: market.Decimal("90"),
		Close: market.Decimal(close), Volume: market.Decimal("1000"),
		OpenTime: openTime, CloseTime: closeTime, ProviderID: providerID, ProviderAssetID: "coinlore-asset",
		ReceivedAt: closeTime.Add(time.Second), ProcessedAt: closeTime.Add(2 * time.Second), Freshness: freshness,
	}
}
