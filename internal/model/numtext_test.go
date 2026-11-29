package model

import "testing"

func TestNormalizeNumber(t *testing.T) {
	tests := []struct {
		in, locale, want string
		ok               bool
	}{
		{"1.234,56", "de", "1234.56", true},
		{"1,234.56", "de", "1234.56", true}, // both separators: unambiguous in any locale
		{"1.234.567,8", "de", "1234567.8", true},
		{"1,234,567.89", "de", "1234567.89", true},
		{"1.234.567", "de", "1234567", true},
		{"1,234,567", "en", "1234567", true},
		{"1.234", "de", "1234", true},
		{"1.234", "en", "1.234", true},
		{"1,234", "de", "1.234", true},
		{"1,234", "en", "1234", true},
		{"1234.567", "de", "1234.567", true}, // 4 digits before: not thousands
		{"12,5", "de", "12.5", true},
		{"12.5", "de", "12.5", true},
		{",5", "de", ".5", true},
		{"(1.234)", "de", "-1234", true},
		{"( 1.234,5 )", "de", "-1234.5", true},
		{"1.234-", "de", "-1234", true}, // SAP trailing minus
		{"−5", "de", "-5", true},        // U+2212
		{"– 5", "de", "-5", true},
		{"+5", "de", "5", true},
		{"1 234,56", "de", "1234.56", true},
		{"1 234,56", "de", "1234.56", true},
		{"1'234.56", "en", "1234.56", true},
		{"1.5E+3", "de", "1.5E+3", true},
		{"1.234.5", "de", "", false},
		{"1.2,3", "de", "", false},
		{"12,34.5", "de", "", false},
		{"1.234,5,6", "de", "", false},
		{"1.234,", "de", "", false},
		{"(-5)", "de", "", false},
		{"-5-", "de", "", false},
		{"12%", "de", "", false},
		{"€ 12", "de", "", false},
		{"abc", "de", "", false},
		{"()", "de", "", false},
	}
	for _, tt := range tests {
		got, ok := NormalizeNumber(tt.in, tt.locale)
		if got != tt.want || ok != tt.ok {
			t.Errorf("NormalizeNumber(%q, %s) = %q %v, want %q %v", tt.in, tt.locale, got, ok, tt.want, tt.ok)
		}
	}
}

func TestLooksNumericAndIsDash(t *testing.T) {
	tests := []struct {
		in            string
		numeric, dash bool
	}{
		{"100", true, false}, {" -50 ", true, false}, {"1.234,56", true, false}, {"1,234.56", true, false},
		{"(1.234)", true, false}, {"1.234-", true, false}, {"1e3", true, false}, {"+5", true, false},
		{"-", false, true}, {" – ", false, true}, {"—", false, true},
		{"", false, false}, {"n/a", false, false}, {"BU 1", false, false}, {"1.2.3,4,5", false, false}, {"2026-10-31", false, false},
	}
	for _, tt := range tests {
		if got := LooksNumeric(tt.in); got != tt.numeric {
			t.Errorf("LooksNumeric(%q) = %v, want %v", tt.in, got, tt.numeric)
		}
		if got := IsDash(tt.in); got != tt.dash {
			t.Errorf("IsDash(%q) = %v, want %v", tt.in, got, tt.dash)
		}
	}
}
