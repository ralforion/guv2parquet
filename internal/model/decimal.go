package model

import (
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

// DECIMAL(38,2) of the value column (PLAN §2.2, decided §9.3): the cent, as
// Excel shows amounts.
const (
	Scale     = 2
	Precision = 38
)

var (
	scaleFactor = new(big.Int).Exp(big.NewInt(10), big.NewInt(Scale), nil)
	maxUnscaled = new(big.Int).Sub(new(big.Int).Exp(big.NewInt(10), big.NewInt(Precision), nil), big.NewInt(1))
	numberRe    = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE]([+-]?\d+))?$`)
)

// maxExponent bounds the exponent of a parsed number; Excel never writes
// more than ±308, and an unbounded one would make big.Rat compute 10^huge.
const maxExponent = 400

// Decimal errors.
var (
	ErrNotANumber = errors.New("not a number")
	ErrOverflow   = errors.New("number exceeds DECIMAL(38,2)")
)

// Decimal is an exact DECIMAL(38,2) value: the unscaled integer value × 10^-Scale.
// It is immutable; the zero value is 0.
type Decimal struct {
	u *big.Int // never mutated after construction; nil = 0
}

// ParseDecimal parses a plain number as Excel stores it in a cell
// ("12050000", "-0.30000000000000004", "1.2345E-5") exactly, without a
// float64 detour, and rounds half away from zero (Excel ROUND semantics) to
// 2 decimals: "2.005" → 2.01, "1234.5600000000001" → 1234.56.
func ParseDecimal(s string) (Decimal, error) { return ParseDecimalShifted(s, 0) }

// ParseDecimalShifted parses s like ParseDecimal after moving the decimal
// point by shift places (2 = × 100: a fraction as percentage), before
// rounding — so "0.45238095" with shift 2 is 45.24, not 45.00.
func ParseDecimalShifted(s string, shift int) (Decimal, error) {
	s = strings.TrimSpace(s)
	m := numberRe.FindStringSubmatch(s)
	if m == nil {
		return Decimal{}, fmt.Errorf("%w: %q", ErrNotANumber, s)
	}
	if m[3] != "" {
		if exp, err := strconv.Atoi(m[3]); err != nil || exp > maxExponent || exp < -maxExponent {
			return Decimal{}, fmt.Errorf("%w: %q exponent out of range", ErrOverflow, s)
		}
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return Decimal{}, fmt.Errorf("%w: %q", ErrNotANumber, s)
	}
	if shift > 0 {
		r.Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(shift)), nil)))
	}
	return fromRat(r)
}

// MustParseDecimal is ParseDecimal for constants in tests and code; it panics
// on invalid input, so never pass it data from a file.
func MustParseDecimal(s string) Decimal {
	d, err := ParseDecimal(s)
	if err != nil {
		panic(err)
	}
	return d
}

// DecimalFromInt returns the whole number v.
func DecimalFromInt(v int64) Decimal {
	return Decimal{u: new(big.Int).Mul(big.NewInt(v), scaleFactor)}
}

// fromRat scales r by 10^Scale and rounds half away from zero.
func fromRat(r *big.Rat) (Decimal, error) {
	scaled := new(big.Rat).Mul(r, new(big.Rat).SetInt(scaleFactor))
	num := new(big.Int).Abs(scaled.Num())
	q, rem := new(big.Int).QuoRem(num, scaled.Denom(), new(big.Int))
	if rem.Lsh(rem, 1).Cmp(scaled.Denom()) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if scaled.Sign() < 0 {
		q.Neg(q)
	}
	if new(big.Int).Abs(q).Cmp(maxUnscaled) > 0 {
		return Decimal{}, fmt.Errorf("%w: %s", ErrOverflow, r.FloatString(Scale))
	}
	return Decimal{u: q}, nil
}

func (d Decimal) unscaled() *big.Int {
	if d.u == nil {
		return new(big.Int)
	}
	return d.u
}

// Unscaled returns a copy of the unscaled integer (value × 10^Scale).
func (d Decimal) Unscaled() *big.Int { return new(big.Int).Set(d.unscaled()) }

// String formats with exactly Scale (2) decimals: "-1234.56", "0.00".
func (d Decimal) String() string {
	u := d.unscaled()
	abs := new(big.Int).Abs(u).String()
	if len(abs) <= Scale {
		abs = strings.Repeat("0", Scale-len(abs)+1) + abs
	}
	s := abs[:len(abs)-Scale] + "." + abs[len(abs)-Scale:]
	if u.Sign() < 0 {
		s = "-" + s
	}
	return s
}

// Sign returns -1, 0 or +1.
func (d Decimal) Sign() int { return d.unscaled().Sign() }

// IsZero reports d == 0.
func (d Decimal) IsZero() bool { return d.Sign() == 0 }

// Cmp compares d and e: -1, 0, +1.
func (d Decimal) Cmp(e Decimal) int { return d.unscaled().Cmp(e.unscaled()) }

// InRange reports whether d fits DECIMAL(38,2). Parsed values always do;
// sums (Add, Sub) may not, so check before encoding a computed value.
func (d Decimal) InRange() bool { return d.unscaled().CmpAbs(maxUnscaled) <= 0 }

// Add returns d + e, exact; the result may exceed DECIMAL(38,2) (see InRange).
func (d Decimal) Add(e Decimal) Decimal {
	return Decimal{u: new(big.Int).Add(d.unscaled(), e.unscaled())}
}

// Sub returns d - e.
func (d Decimal) Sub(e Decimal) Decimal {
	return Decimal{u: new(big.Int).Sub(d.unscaled(), e.unscaled())}
}

// Neg returns -d.
func (d Decimal) Neg() Decimal { return Decimal{u: new(big.Int).Neg(d.unscaled())} }

// Abs returns |d|.
func (d Decimal) Abs() Decimal { return Decimal{u: new(big.Int).Abs(d.unscaled())} }

// Float64 returns the nearest float64 (for display and tolerances only).
func (d Decimal) Float64() float64 {
	f, _ := new(big.Rat).SetFrac(d.unscaled(), scaleFactor).Float64()
	return f
}

// Bytes16 encodes the unscaled value as 16-byte big-endian two's complement,
// the FIXED_LEN_BYTE_ARRAY(16) representation of DECIMAL(38,2) in Parquet.
// ok is false (and the bytes zero) when d exceeds DECIMAL(38,2): such a value
// would wrap to a wrong number, or not fit 16 bytes at all.
func (d Decimal) Bytes16() (out [16]byte, ok bool) {
	if !d.InRange() {
		return out, false
	}
	u := d.unscaled()
	if u.Sign() >= 0 {
		u.FillBytes(out[:])
		return out, true
	}
	// two's complement: 2^128 + u
	twos := new(big.Int).Add(new(big.Int).Lsh(big.NewInt(1), 128), u)
	twos.FillBytes(out[:])
	return out, true
}

// DecimalFromBytes16 decodes Bytes16.
func DecimalFromBytes16(b [16]byte) Decimal {
	u := new(big.Int).SetBytes(b[:])
	if b[0]&0x80 != 0 {
		u.Sub(u, new(big.Int).Lsh(big.NewInt(1), 128))
	}
	return Decimal{u: u}
}

// Ptr16 returns a pointer to Bytes16, for the optional Parquet value column;
// nil (NULL) when d exceeds DECIMAL(38,2) — callers report that via InRange.
func (d Decimal) Ptr16() *[16]byte {
	b, ok := d.Bytes16()
	if !ok {
		return nil
	}
	return &b
}
