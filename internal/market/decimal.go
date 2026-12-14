package market

import (
	"errors"
	"math/big"
)

type Decimal string

const maximumDecimalLength = 128

func ParseDecimal(value string) (Decimal, error) {
	if len(value) == 0 || len(value) > maximumDecimalLength {
		return "", errors.New("decimal length is invalid")
	}
	negative := value[0] == '-'
	position := 0
	if negative {
		position++
	}
	if position == len(value) {
		return "", errors.New("decimal value is invalid")
	}
	integerStart := position
	for position < len(value) && value[position] >= '0' && value[position] <= '9' {
		position++
	}
	if position == integerStart || (position-integerStart > 1 && value[integerStart] == '0') {
		return "", errors.New("decimal integer portion is invalid")
	}
	if position < len(value) && value[position] == '.' {
		position++
		fractionStart := position
		for position < len(value) && value[position] >= '0' && value[position] <= '9' {
			position++
		}
		if position == fractionStart {
			return "", errors.New("decimal fraction is invalid")
		}
	}
	if position != len(value) {
		return "", errors.New("decimal value is invalid")
	}
	if negative {
		isZero := true
		for _, char := range value[1:] {
			if char != '0' && char != '.' {
				isZero = false
				break
			}
		}
		if isZero {
			return "", errors.New("negative zero is not a valid decimal")
		}
	}
	return Decimal(value), nil
}

func (d Decimal) compare(other Decimal) (int, error) {
	left, err := ParseDecimal(string(d))
	if err != nil {
		return 0, err
	}
	right, err := ParseDecimal(string(other))
	if err != nil {
		return 0, err
	}
	leftRat, ok := new(big.Rat).SetString(string(left))
	if !ok {
		return 0, errors.New("decimal value cannot be compared")
	}
	rightRat, ok := new(big.Rat).SetString(string(right))
	if !ok {
		return 0, errors.New("decimal value cannot be compared")
	}
	return leftRat.Cmp(rightRat), nil
}

func (d Decimal) positive() bool {
	comparison, err := d.compare("0")
	return err == nil && comparison > 0
}

func (d Decimal) nonNegative() bool {
	comparison, err := d.compare("0")
	return err == nil && comparison >= 0
}
