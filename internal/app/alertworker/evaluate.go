package alertworker

import (
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/google/uuid"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
	"github.com/goodaarzii/Chirypto/internal/market"
)

const PercentChangeOutputPlaces = 8

var ErrInvalidEvaluation = errors.New("alert evaluation input is invalid")

type RuleEvaluationContext struct {
	Rule            appalert.Rule
	ProviderID      market.ProviderID
	StateRevision   int64
	ConditionActive bool
	LastTriggeredAt *time.Time
}

type RuleEvaluation struct {
	RuleID             uuid.UUID
	RuleRevision       int64
	ProviderID         market.ProviderID
	LastQuoteEventID   uuid.UUID
	LastQuoteEventTime time.Time
	Evaluated          bool
	ConditionActive    bool
	LastTriggeredAt    *time.Time
	Trigger            *appalert.Trigger
}

type RuleEvaluator struct{}

func NewRuleEvaluator() *RuleEvaluator {
	return &RuleEvaluator{}
}

func (e *RuleEvaluator) EvaluateQuote(quote market.Quote, quoteEventID uuid.UUID, rules []RuleEvaluationContext,
	reference *market.Candle, detectedAt time.Time) ([]RuleEvaluation, error) {
	if e == nil || quoteEventID == uuid.Nil || detectedAt.IsZero() || quote.Validate() != nil {
		return nil, ErrInvalidEvaluation
	}
	if quote.Freshness != market.FreshnessFresh {
		return nil, nil
	}
	results := make([]RuleEvaluation, 0, len(rules))
	for _, state := range rules {
		rule := state.Rule
		if !validEvaluationRule(rule, quote) {
			return nil, ErrInvalidEvaluation
		}
		if state.ProviderID != "" && state.ProviderID != quote.ProviderID {
			return nil, ErrInvalidEvaluation
		}
		result := RuleEvaluation{
			RuleID: rule.ID, RuleRevision: rule.Revision, ProviderID: quote.ProviderID,
			LastQuoteEventID: quoteEventID, LastQuoteEventTime: quote.EventTime.UTC(),
		}
		conditionWasActive := state.ConditionActive && state.StateRevision == rule.Revision
		lastTriggeredAt := cloneTime(state.LastTriggeredAt)
		conditionMet := false
		var changeValue string
		var referenceClose string
		var referenceCloseTime *time.Time
		var referenceProviderAssetID string
		if rule.Type == appalert.PercentUp || rule.Type == appalert.PercentDown {
			if !qualifyingReference(reference, rule.AssetID, quote, quote.EventTime) {
				results = append(results, result)
				continue
			}
			change, err := percentChange(quote.Price, reference.Close)
			if err != nil {
				return nil, fmt.Errorf("calculate alert percentage change: %w", err)
			}
			threshold, err := positiveRational(rule.Threshold)
			if err != nil {
				return nil, ErrInvalidEvaluation
			}
			switch rule.Type {
			case appalert.PercentUp:
				conditionMet = change.Cmp(threshold) >= 0
			case appalert.PercentDown:
				conditionMet = change.Cmp(new(big.Rat).Neg(threshold)) <= 0
			}
			changeValue = change.FloatString(PercentChangeOutputPlaces)
			referenceClose = string(reference.Close)
			closeTime := reference.CloseTime.UTC()
			referenceCloseTime = &closeTime
			referenceProviderAssetID = reference.ProviderAssetID
		} else {
			price, err := positiveRational(string(quote.Price))
			if err != nil {
				return nil, ErrInvalidEvaluation
			}
			threshold, err := positiveRational(rule.Threshold)
			if err != nil {
				return nil, ErrInvalidEvaluation
			}
			switch rule.Type {
			case appalert.PriceAbove:
				conditionMet = price.Cmp(threshold) > 0
			case appalert.PriceBelow:
				conditionMet = price.Cmp(threshold) < 0
			default:
				return nil, ErrInvalidEvaluation
			}
		}
		result.Evaluated = true
		result.ConditionActive = conditionMet
		result.LastTriggeredAt = lastTriggeredAt
		if conditionMet && !conditionWasActive {
			cooldownElapsed := lastTriggeredAt == nil || !detectedAt.UTC().Before(lastTriggeredAt.Add(time.Duration(rule.CooldownSeconds)*time.Second))
			if cooldownElapsed {
				triggeredAt := quote.EventTime.UTC()
				detectedAtUTC := detectedAt.UTC()
				triggerID := triggerID(rule.ID, quote.ProviderID, quoteEventID)
				trigger := appalert.Trigger{
					ID: triggerID, NotificationID: uuid.NewSHA1(uuid.NameSpaceURL, []byte("alert-notification:"+triggerID.String())),
					AlertRuleID: rule.ID, OwnerID: rule.OwnerID,
					AssetID: rule.AssetID, RuleType: rule.Type, RuleRevision: rule.Revision,
					QuoteCurrency: rule.QuoteCurrency, ProviderID: string(quote.ProviderID),
					QuoteEventID: quoteEventID, ConditionWindowEventID: quoteEventID,
					Threshold: rule.Threshold, Price: string(quote.Price), PercentChange: changeValue,
					ReferenceClose: referenceClose, ReferenceCloseTime: referenceCloseTime,
					ReferenceProviderAssetID: referenceProviderAssetID,
					TriggeredAt:              triggeredAt, DetectedAt: detectedAtUTC,
				}
				result.Trigger = &trigger
				result.LastTriggeredAt = &detectedAtUTC
			}
		}
		results = append(results, result)
	}
	return results, nil
}

func validEvaluationRule(rule appalert.Rule, quote market.Quote) bool {
	if rule.ID == uuid.Nil || rule.OwnerID == uuid.Nil || rule.AssetID != quote.AssetID ||
		rule.QuoteCurrency != quote.QuoteCurrency || rule.QuoteCurrency != market.QuoteCurrencyUSD ||
		rule.Revision < 1 || !rule.Type.Valid() || rule.CooldownSeconds < appalert.MinimumCooldownSeconds ||
		rule.CooldownSeconds > appalert.MaximumCooldownSeconds {
		return false
	}
	if _, err := positiveRational(rule.Threshold); err != nil {
		return false
	}
	return true
}

func qualifyingReference(reference *market.Candle, assetID uuid.UUID, quote market.Quote, quoteEventTime time.Time) bool {
	return reference != nil && reference.Validate() == nil && reference.AssetID == assetID &&
		reference.QuoteCurrency == market.QuoteCurrencyUSD && reference.Interval == market.CandleIntervalDaily &&
		reference.ProviderID == quote.ProviderID && !reference.CloseTime.After(quoteEventTime)
}

func positiveRational(value string) (*big.Rat, error) {
	decimal, err := market.ParseDecimal(value)
	if err != nil {
		return nil, err
	}
	rational, ok := new(big.Rat).SetString(string(decimal))
	if !ok || rational.Sign() <= 0 {
		return nil, errors.New("decimal value must be positive")
	}
	return rational, nil
}

func percentChange(price, referenceClose market.Decimal) (*big.Rat, error) {
	priceValue, err := positiveRational(string(price))
	if err != nil {
		return nil, err
	}
	closeValue, err := positiveRational(string(referenceClose))
	if err != nil {
		return nil, err
	}
	change := new(big.Rat).Sub(priceValue, closeValue)
	change.Quo(change, closeValue)
	change.Mul(change, big.NewRat(100, 1))
	return change, nil
}

func triggerID(ruleID uuid.UUID, providerID market.ProviderID, quoteEventID uuid.UUID) uuid.UUID {
	identity := fmt.Sprintf("alert-trigger:%s:%s:%s", ruleID, providerID, quoteEventID)
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte(identity))
}

func cloneTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	cloned := value.UTC()
	return &cloned
}
