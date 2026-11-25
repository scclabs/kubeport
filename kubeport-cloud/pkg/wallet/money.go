// Copyright 2026 The scclabs Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package wallet

import (
	"fmt"
	"math/big"
	"strings"
)

// maxScale bounds accepted decimal places. A per-GPU-hour price can be quoted
// with four to six digits; anything beyond that is a typo, not a price.
const maxScale = 6

type bigRat = big.Rat

// Parse converts a plain decimal string into an exact rational.
//
// Accepted: "0", "100", "100.5", "+1.25", "-1.25". Rejected: exponents, NaN,
// Inf, fractions, thousands separators, empty strings, and more than six
// fraction digits. Rejecting is deliberate: silently accepting a malformed
// price is how a tenant gets charged the wrong amount.
func Parse(s string) (*big.Rat, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, fmt.Errorf("%w: empty string", ErrInvalidAmount)
	}
	i := 0
	if s[0] == '+' || s[0] == '-' {
		i = 1
	}
	digits, frac := 0, 0
	dot := false
	for ; i < len(s); i++ {
		c := s[i]
		if c == '.' {
			if dot {
				return nil, fmt.Errorf("%w: %q has more than one decimal point", ErrInvalidAmount, s)
			}
			dot = true
			continue
		}
		if c < '0' || c > '9' {
			return nil, fmt.Errorf("%w: %q contains %q", ErrInvalidAmount, s, string(c))
		}
		digits++
		if dot {
			frac++
		}
	}
	if digits == 0 {
		return nil, fmt.Errorf("%w: %q has no digits", ErrInvalidAmount, s)
	}
	if frac > maxScale {
		return nil, fmt.Errorf("%w: %q has more than %d fraction digits", ErrInvalidAmount, s, maxScale)
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrInvalidAmount, s)
	}
	return r, nil
}

// Format renders r with exactly two fraction digits, rounding halves away
// from zero. This is the form every balance and total is stored in.
func Format(r *big.Rat) string { return formatScaled(r, 2, true) }

// FormatDown renders r with two fraction digits, truncating toward zero. It is
// used for refunds so an rounding artifact can never pay out more than the
// original charge.
func FormatDown(r *big.Rat) string { return formatScaled(r, 2, false) }

func formatScaled(r *big.Rat, places int, roundHalfAway bool) string {
	if r == nil {
		return "0.00"
	}
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(places)), nil)
	x := new(big.Rat).Mul(r, new(big.Rat).SetInt(scale))
	n, d := x.Num(), x.Denom()
	q, rem := new(big.Int).QuoRem(n, d, new(big.Int))
	if roundHalfAway {
		twice := new(big.Int).Abs(rem)
		twice.Lsh(twice, 1)
		if twice.Cmp(d) >= 0 {
			if n.Sign() < 0 {
				q.Sub(q, big.NewInt(1))
			} else {
				q.Add(q, big.NewInt(1))
			}
		}
	}
	neg := q.Sign() < 0
	digits := new(big.Int).Abs(q).String()
	for len(digits) <= places {
		digits = "0" + digits
	}
	out := digits[:len(digits)-places] + "." + digits[len(digits)-places:]
	if neg && strings.Trim(out, "0.") != "" {
		out = "-" + out
	}
	return out
}

// Add returns a+b formatted with two fraction digits.
func Add(a, b string) (string, error) {
	x, err := Parse(a)
	if err != nil {
		return "", err
	}
	y, err := Parse(b)
	if err != nil {
		return "", err
	}
	return Format(new(big.Rat).Add(x, y)), nil
}

// Sub returns a-b formatted with two fraction digits. The result can be
// negative; callers that debit must check the sign themselves.
func Sub(a, b string) (string, error) {
	x, err := Parse(a)
	if err != nil {
		return "", err
	}
	y, err := Parse(b)
	if err != nil {
		return "", err
	}
	return Format(new(big.Rat).Sub(x, y)), nil
}

// Cmp compares two amounts: -1 if a<b, 0 if equal, +1 if a>b.
func Cmp(a, b string) (int, error) {
	x, err := Parse(a)
	if err != nil {
		return 0, err
	}
	y, err := Parse(b)
	if err != nil {
		return 0, err
	}
	return x.Cmp(y), nil
}

// Positive reports whether s parses and is greater than zero.
func Positive(s string) (bool, error) {
	r, err := Parse(s)
	if err != nil {
		return false, err
	}
	return r.Sign() > 0, nil
}

// Mul multiplies two decimal strings exactly and formats the product.
func Mul(a, b string) (string, error) {
	x, err := Parse(a)
	if err != nil {
		return "", err
	}
	y, err := Parse(b)
	if err != nil {
		return "", err
	}
	return Format(new(big.Rat).Mul(x, y)), nil
}
