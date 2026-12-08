package model

import (
	"errors"
	"fmt"
	"testing"
)

func TestParseDecimal(t *testing.T) {
	tests := []struct{ in, want string }{
		{"12050000", "12050000.00"},
		{"-650000", "-650000.00"},
		{"0", "0.00"},
		{"0.30000000000000004", "0.30"},   // =0.1+0.2 as Excel stores it
		{"1234.5600000000001", "1234.56"}, // float artefact of a formula total
		{"-1234.5599999999999", "-1234.56"},
		{"2.005", "2.01"}, // half away from zero, like Excel ROUND
		{"-2.005", "-2.01"},
		{"2.00499999", "2.00"},
		{"0.005", "0.01"},
		{"-0.004", "0.00"}, // no negative zero
		{"1E-3", "0.00"},
		{"1.23456789E+5", "123456.79"},
		{"0.4524", "0.45"}, // a percentage as fraction: see ParseDecimalShifted
		{"-3.5e2", "-350.00"},
		{"+7", "7.00"},
		{".5", "0.50"},
		{"5.", "5.00"},
		{" 42 ", "42.00"},
		{"999999999999999999999999999999999999.99", "999999999999999999999999999999999999.99"}, // 38 digits
		{"1.7976931348623157E+30", "1797693134862315700000000000000.00"},
	}
	for _, tt := range tests {
		d, err := ParseDecimal(tt.in)
		if err != nil || d.String() != tt.want {
			t.Errorf("ParseDecimal(%q) = %s, %v; want %s", tt.in, d, err, tt.want)
		}
	}
}

func TestParseDecimalErrors(t *testing.T) {
	tests := []struct {
		in   string
		want error
	}{
		{"", ErrNotANumber},
		{"abc", ErrNotANumber},
		{"1/3", ErrNotANumber},
		{"0x10", ErrNotANumber},
		{"1,5", ErrNotANumber},
		{"(1.234)", ErrNotANumber},
		{"1.234,56", ErrNotANumber},
		{"Inf", ErrNotANumber},
		{"NaN", ErrNotANumber},
		{"#REF!", ErrNotANumber},
		{"1e", ErrNotANumber},
		{"--1", ErrNotANumber},
		{"1e500", ErrOverflow},
		{"1e-999999999", ErrOverflow},
		{"1000000000000000000000000000000000000", ErrOverflow}, // 37 integer digits + 2 decimals = 39
		{"-1.7976931348623157E+308", ErrOverflow},
	}
	for _, tt := range tests {
		if _, err := ParseDecimal(tt.in); !errors.Is(err, tt.want) {
			t.Errorf("ParseDecimal(%q) err = %v, want %v", tt.in, err, tt.want)
		}
	}
}

func TestDecimalBytes16(t *testing.T) {
	tests := []struct {
		in   string
		want string // hex of the 16 bytes
	}{
		{"0", "00000000000000000000000000000000"},
		{"1", "00000000000000000000000000000064"},  // unscaled 100
		{"-1", "ffffffffffffffffffffffffffffff9c"}, // -100
		{"0.01", "00000000000000000000000000000001"},
		{"-0.01", "ffffffffffffffffffffffffffffffff"},
	}
	for _, tt := range tests {
		d := MustParseDecimal(tt.in)
		b, ok := d.Bytes16()
		if !ok {
			t.Fatalf("%s.Bytes16() not ok", tt.in)
		}
		if got := fmt.Sprintf("%x", b); got != tt.want {
			t.Errorf("%s.Bytes16() = %s, want %s", tt.in, got, tt.want)
		}
		if back := DecimalFromBytes16(b); back.Cmp(d) != 0 {
			t.Errorf("round trip %s → %s", tt.in, back)
		}
	}
	for _, s := range []string{"999999999999999999999999999999999999.99", "-999999999999999999999999999999999999.99", "-12050000.5", "1396500"} {
		d := MustParseDecimal(s)
		b, ok := d.Bytes16()
		if back := DecimalFromBytes16(b); !ok || back.String() != d.String() {
			t.Errorf("round trip %s → %s (ok %v)", d, back, ok)
		}
		if p := d.Ptr16(); p == nil || *p != b {
			t.Errorf("Ptr16 mismatch for %s", d)
		}
	}
}

// TestDecimalOutOfRange: sums can exceed DECIMAL(38,2); encoding them must
// neither wrap to a wrong (negative) number nor panic (FillBytes on > 16 bytes).
func TestDecimalOutOfRange(t *testing.T) {
	top := MustParseDecimal("999999999999999999999999999999999999.99")
	big9e35 := MustParseDecimal("9e35")
	tests := []struct {
		name string
		d    Decimal
		in   bool
	}{
		{"max", top, true},
		{"-max", top.Neg(), true},
		{"max + 0.01", top.Add(MustParseDecimal("0.01")), false},
		{"-max - 0.01", top.Neg().Sub(MustParseDecimal("0.01")), false},
		{"2 × 9e35 (wraps negative in 128 bits)", big9e35.Add(big9e35), false},
		{"4 × 9e35 (beyond 128 bits)", big9e35.Add(big9e35).Add(big9e35).Add(big9e35), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.d.InRange(); got != tt.in {
				t.Fatalf("InRange = %v, want %v", got, tt.in)
			}
			b, ok := tt.d.Bytes16()
			if ok != tt.in || (!ok && b != [16]byte{}) {
				t.Errorf("Bytes16 ok = %v (%x), want %v", ok, b, tt.in)
			}
			if p := tt.d.Ptr16(); (p != nil) != tt.in {
				t.Errorf("Ptr16 = %v, want non-nil %v", p, tt.in)
			}
		})
	}
}

func TestDecimalArithmetic(t *testing.T) {
	a, b := MustParseDecimal("0.1"), MustParseDecimal("0.2")
	if got := a.Add(b); got.Cmp(MustParseDecimal("0.3")) != 0 || got.String() != "0.30" {
		t.Errorf("0.1 + 0.2 = %s (exact, unlike float64)", got)
	}
	if got := a.Sub(b); got.String() != "-0.10" || got.Sign() != -1 || got.Abs().String() != "0.10" || got.Neg().String() != "0.10" {
		t.Errorf("0.1 - 0.2 = %s", got)
	}
	var zero Decimal
	if !zero.IsZero() || zero.String() != "0.00" || zero.Cmp(DecimalFromInt(0)) != 0 || zero.Add(a).Cmp(a) != 0 {
		t.Errorf("zero value misbehaves: %s", zero)
	}
	if DecimalFromInt(-1396500).String() != "-1396500.00" {
		t.Errorf("DecimalFromInt = %s", DecimalFromInt(-1396500))
	}
	if f := MustParseDecimal("-1234.5678").Float64(); f != -1234.57 {
		t.Errorf("Float64 = %v", f)
	}
	u := a.Unscaled()
	u.SetInt64(999) // must not change a
	if a.String() != "0.10" {
		t.Errorf("Unscaled leaked internal state: %s", a)
	}
}

// Percent-formatted cells are stored as Excel shows them: the fraction × 100,
// shifted before rounding.
func TestParseDecimalShifted(t *testing.T) {
	for _, tt := range []struct {
		in    string
		shift int
		want  string
	}{
		{"0.45238095238095238", 2, "45.24"},
		{"0.4524", 2, "45.24"},
		{"-0.0005", 2, "-0.05"},
		{"0.00005", 2, "0.01"}, // half away from zero after the shift
		{"1", 2, "100.00"},
		{"1234.5678", 0, "1234.57"},
	} {
		d, err := ParseDecimalShifted(tt.in, tt.shift)
		if err != nil || d.String() != tt.want {
			t.Errorf("ParseDecimalShifted(%q, %d) = %s, %v; want %s", tt.in, tt.shift, d, err, tt.want)
		}
	}
}

func TestMustParseDecimalPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("MustParseDecimal(\"x\") did not panic")
		}
	}()
	MustParseDecimal("x")
}
