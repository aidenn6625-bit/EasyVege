package inventory

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/easyvege/backend/internal/db"
	"github.com/jackc/pgx/v5/pgtype"
)

// Qty is a stock quantity stored as an integer number of thousandths, matching
// the NUMERIC(12,3) columns exactly. Using an integer avoids float rounding
// (0.1 + 0.2 != 0.3) when stock is added up and split across batches.
//
// It reads and writes JSON as a plain number (2.5) and pgx as NUMERIC.
type Qty int64

const (
	qtyScale = 1000
	// MaxQty is the largest value NUMERIC(12,3) can hold: 999,999,999.999.
	MaxQty Qty = 999_999_999_999
)

var errQtyFormat = errors.New("must be a number with at most 3 decimal places")

// Send Qty parameters as NUMERIC even when pgx has to infer parameter types
// itself (simple protocol behind a connection pooler); see db.PoolConfig.
func init() { db.RegisterDefaultType(Qty(0), "numeric") }

// ParseQty parses a decimal string such as "12", "2.5" or "0.125".
func ParseQty(s string) (Qty, error) {
	r, ok := new(big.Rat).SetString(strings.TrimSpace(s))
	if !ok {
		return 0, errQtyFormat
	}
	r.Mul(r, big.NewRat(qtyScale, 1))
	if !r.IsInt() {
		return 0, errQtyFormat
	}
	n := r.Num()
	if !n.IsInt64() || n.Int64() > int64(MaxQty) || n.Int64() < -int64(MaxQty) {
		return 0, errors.New("is too large")
	}
	return Qty(n.Int64()), nil
}

// String formats the quantity without trailing zeros: 2500 -> "2.5".
func (q Qty) String() string {
	sign := ""
	v := int64(q)
	if v < 0 {
		sign, v = "-", -v
	}
	whole, frac := v/qtyScale, v%qtyScale
	if frac == 0 {
		return fmt.Sprintf("%s%d", sign, whole)
	}
	return strings.TrimRight(fmt.Sprintf("%s%d.%03d", sign, whole, frac), "0")
}

func (q Qty) MarshalJSON() ([]byte, error) { return []byte(q.String()), nil }

// UnmarshalJSON accepts only a JSON number; null leaves the quantity at zero
// so that validation reports it as "must be greater than 0".
func (q *Qty) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if string(b) == "null" {
		*q = 0
		return nil
	}
	if len(b) == 0 || b[0] == '"' {
		return errQtyFormat
	}
	v, err := ParseQty(string(b))
	if err != nil {
		return err
	}
	*q = v
	return nil
}

// ScanNumeric lets pgx scan a NUMERIC column straight into a Qty.
func (q *Qty) ScanNumeric(n pgtype.Numeric) error {
	if !n.Valid {
		*q = 0
		return nil
	}
	if n.NaN || n.InfinityModifier != pgtype.Finite {
		return errors.New("quantity is not a finite number")
	}
	// value = Int * 10^Exp; we want value * 1000 = Int * 10^(Exp+3).
	v := new(big.Int).Set(n.Int)
	if shift := int64(n.Exp) + 3; shift >= 0 {
		v.Mul(v, new(big.Int).Exp(big.NewInt(10), big.NewInt(shift), nil))
	} else {
		div := new(big.Int).Exp(big.NewInt(10), big.NewInt(-shift), nil)
		var rem big.Int
		v.QuoRem(v, div, &rem)
		if rem.Sign() != 0 {
			return fmt.Errorf("quantity %s has more than 3 decimal places", n.Int)
		}
	}
	if !v.IsInt64() {
		return errors.New("quantity out of range")
	}
	*q = Qty(v.Int64())
	return nil
}

// NumericValue lets pgx send a Qty as a NUMERIC parameter.
func (q Qty) NumericValue() (pgtype.Numeric, error) {
	return pgtype.Numeric{Int: big.NewInt(int64(q)), Exp: -3, Valid: true}, nil
}
