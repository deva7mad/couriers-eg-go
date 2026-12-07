package couriers

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// DefaultCurrency is the currency [EGP] amounts and quotes are in unless told otherwise.
const DefaultCurrency = "EGP"

// Money is an amount in a currency's minor units (piastres, cents). Never a float: prices are
// stored, compared and summed as integers, and only [Money.Decimal] and [Money.Format] divide.
// The zero value is zero in no currency; build amounts with [EGP] or [NewMoney].
type Money struct {
	Minor    int64
	Currency string
}

// EGP is an amount in Egyptian piastres: EGP(47500) is EGP 475.00. It panics on a negative
// amount, which is a programming error (use [NewMoney] to check one that comes from input).
func EGP(minor int64) Money {
	m, err := NewMoney(minor, DefaultCurrency)
	if err != nil {
		panic(err)
	}
	return m
}

// NewMoney is an amount in minor units of a currency ("" means [DefaultCurrency]). An amount
// can't be negative.
func NewMoney(minor int64, currency string) (Money, error) {
	if minor < 0 {
		return Money{}, fmt.Errorf("couriers: an amount can't be negative: %d", minor)
	}
	if currency == "" {
		currency = DefaultCurrency
	}
	return Money{Minor: minor, Currency: currency}, nil
}

// ParseMoney reads an amount as typed into a form ("149.50", "149.5", "149") without going
// through a float; a third decimal rounds half up.
func ParseMoney(amount, currency string) (Money, error) {
	text := strings.TrimSpace(amount)
	whole, frac, _ := strings.Cut(text, ".")
	if whole == "" {
		whole = "0"
	}
	units, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || strings.HasPrefix(whole, "+") {
		return Money{}, fmt.Errorf("couriers: not an amount: %q", amount)
	}
	for _, r := range frac {
		if r < '0' || r > '9' {
			return Money{}, fmt.Errorf("couriers: not an amount: %q", amount)
		}
	}
	digits := (frac + "000")[:3]
	cents, _ := strconv.ParseInt(digits[:2], 10, 64)
	if digits[2] >= '5' {
		cents++
	}
	if units < 0 || strings.HasPrefix(whole, "-") {
		return Money{}, fmt.Errorf("couriers: an amount can't be negative: %q", amount)
	}
	return NewMoney(units*100+cents, currency)
}

// Times is the amount multiplied by a quantity.
func (m Money) Times(quantity int64) Money { return Money{m.Minor * quantity, m.Currency} }

// Plus adds another amount (in the same currency).
func (m Money) Plus(other Money) Money { return Money{m.Minor + other.Minor, m.Currency} }

// Minus subtracts another amount (in the same currency).
func (m Money) Minus(other Money) Money { return Money{m.Minor - other.Minor, m.Currency} }

// IsGreaterThan compares two amounts in the same currency.
func (m Money) IsGreaterThan(other Money) bool { return m.Minor > other.Minor }

// IsZero reports whether the amount is nothing.
func (m Money) IsZero() bool { return m.Minor == 0 }

// Decimal is the amount in major units with two decimals ("475.00"), as carriers' APIs want it.
func (m Money) Decimal() string {
	sign := ""
	minor := m.Minor
	if minor < 0 {
		sign, minor = "-", -minor
	}
	return fmt.Sprintf("%s%d.%02d", sign, minor/100, minor%100)
}

// major is the amount as a JSON number in major units, for the carriers' APIs (round(minor/100, 2)).
func (m Money) major() float64 { return float64(m.Minor) / 100 }

// Format is the amount for people: "EGP 3,499" (a whole amount drops the ".00"), "EGP 107.16",
// or in Arabic with Arabic-Indic digits ("١٠٧٫١٦ ج.م.").
func (m Money) Format(locale Locale) string {
	minor := m.Minor
	negative := minor < 0
	if negative {
		minor = -minor
	}
	whole := groupThousands(strconv.FormatInt(minor/100, 10))
	number := whole
	if minor%100 != 0 {
		number = fmt.Sprintf("%s.%02d", whole, minor%100)
	}
	if negative {
		number = "-" + number
	}
	currency := m.Currency
	if currency == "" {
		currency = DefaultCurrency
	}
	if locale != Arabic {
		return currency + " " + number
	}
	arabic := strings.NewReplacer(
		"0", "٠", "1", "١", "2", "٢", "3", "٣", "4", "٤", "5", "٥", "6", "٦", "7", "٧", "8", "٨", "9", "٩", ".", "٫", ",", "٬",
	).Replace(number)
	if currency == "EGP" {
		return arabic + " ج.م."
	}
	return arabic + " " + currency
}

// String is the English format, for logs and %v.
func (m Money) String() string { return m.Format(English) }

// MarshalJSON writes {"amount": minor, "currency": "EGP", "formatted": "EGP 475"}.
func (m Money) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Amount    int64  `json:"amount"`
		Currency  string `json:"currency"`
		Formatted string `json:"formatted"`
	}{m.Minor, m.Currency, m.Format(English)})
}

// UnmarshalJSON reads what MarshalJSON writes (the formatted text is ignored).
func (m *Money) UnmarshalJSON(data []byte) error {
	var raw struct {
		Amount   int64  `json:"amount"`
		Currency string `json:"currency"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*m = Money{raw.Amount, raw.Currency}
	return nil
}

func groupThousands(digits string) string {
	if len(digits) <= 3 {
		return digits
	}
	var b strings.Builder
	head := len(digits) % 3
	if head > 0 {
		b.WriteString(digits[:head])
	}
	for i := head; i < len(digits); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(digits[i : i+3])
	}
	return b.String()
}
