package couriers

import (
	"encoding/json"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"
)

// RateCard is a carrier's contract prices, stated the way the contract states them: EGP and
// percent. The pricers turn them into minor units, rounding each line to the piastre. It has the
// PHP package's shape (config('couriers-eg.rate_cards.<carrier>')), so the same JSON loads here.
//
//	Type       "zone" for the common shape ([ZoneRateCard]); empty for the carrier's own
//	           contract arithmetic (Bosta, J&T, SideUp)
//	Rates      a price table: per carrier, kind × zone, zone × first/extra kg, courier × zone…
//	Fees       flat numbers: size fees, COD, insurance, postal, VAT…
//	Zones      governorate => zone id ("" = not served)
//	CityZones  towns priced apart from their governorate (Obour, North Coast…)
type RateCard struct {
	Type      string                 `json:"type,omitempty"`
	Rates     map[string]any         `json:"rates,omitempty"`
	Fees      map[string]float64     `json:"fees,omitempty"`
	Zones     map[Governorate]string `json:"zones,omitempty"`
	CityZones []CityZone             `json:"city_zones,omitempty"`
}

// CityZone is a list of towns priced in one zone, apart from their governorate.
type CityZone struct {
	Zone  string   `json:"zone"`
	Names []string `json:"names"`
}

// UnmarshalJSON is lenient the way PHP config is: fees and zones may be numbers or numeric strings.
func (c *RateCard) UnmarshalJSON(data []byte) error {
	var raw struct {
		Type      string                     `json:"type"`
		Rates     map[string]any             `json:"rates"`
		Fees      map[string]json.RawMessage `json:"fees"`
		Zones     map[string]json.RawMessage `json:"zones"`
		CityZones []struct {
			Zone  json.RawMessage `json:"zone"`
			Names []string        `json:"names"`
		} `json:"city_zones"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*c = RateCard{Type: raw.Type, Rates: raw.Rates, Fees: map[string]float64{}, Zones: map[Governorate]string{}}
	for k, v := range raw.Fees {
		decoded, _ := decodeJSON(v)
		if f, ok := numeric(decoded); ok {
			c.Fees[k] = f
		}
	}
	for k, v := range raw.Zones {
		decoded, _ := decodeJSON(v)
		c.Zones[Governorate(k)] = str(decoded)
	}
	for _, row := range raw.CityZones {
		decoded, _ := decodeJSON(row.Zone)
		c.CityZones = append(c.CityZones, CityZone{Zone: str(decoded), Names: row.Names})
	}
	return nil
}

// IsEmpty reports a card with nothing in it (PHP's falsy array).
func (c RateCard) IsEmpty() bool {
	return c.Type == "" && len(c.Rates) == 0 && len(c.Fees) == 0 && len(c.Zones) == 0 && len(c.CityZones) == 0
}

// rate reads a price from the rates table by path ("forward", "1"); false when missing or "".
func (c RateCard) rate(path ...string) (float64, bool) {
	var node any = c.genericRates()
	for _, key := range path {
		node = dig(node, key)
	}
	if node == nil || node == "" {
		return 0, false
	}
	return numeric(node)
}

func (c RateCard) genericRates() any {
	raw, err := json.Marshal(c.Rates)
	if err != nil {
		return nil
	}
	decoded, _ := decodeJSON(raw)
	return decoded
}

func (c RateCard) fee(key string) float64 { return c.Fees[key] }

// ZoneFor is the zone the parcel is priced in: a town named in CityZones wins over its
// governorate; "" (or a missing governorate) is not served.
func (c RateCard) ZoneFor(p Parcel) (zone string, ok bool) {
	var typed []string
	for _, locality := range p.Localities {
		if n := NormalizeTown(locality); n != "" {
			typed = append(typed, n)
		}
	}
	for _, row := range c.CityZones {
		for _, name := range row.Names {
			name = NormalizeTown(name)
			for _, locality := range typed {
				if name != "" && (locality == name || strings.HasPrefix(locality, name+" ")) {
					return row.Zone, true
				}
			}
		}
	}
	if p.Governorate == "" {
		return "", false
	}
	zone = c.Zones[p.Governorate]
	return zone, zone != ""
}

// minor turns EGP into piastres, rounded half up.
func minor(egp float64) int64 { return phpRound(egp * 100) }

// percentOf is a percent of an amount in minor units, rounded half up to the piastre.
func percentOf(amount int64, percent float64) int64 {
	return phpRound(float64(amount) * percent / 100)
}

// phpRound is PHP's round() to an integer for the non-negative amounts rate cards deal in.
func phpRound(value float64) int64 {
	if value < 0 {
		return int64(math.Ceil(value - 0.5))
	}
	return int64(math.Floor(value + 0.5))
}

func kilos(grams int) int64 {
	k := int64(math.Ceil(float64(grams) / 1000))
	if k < 1 {
		return 1
	}
	return k
}

// RateCardPricer prices a parcel from a contract's rate card. Pure: no I/O, so every price is
// unit-tested.
type RateCardPricer interface {
	Quote(p Parcel) Quote
	ZoneFor(p Parcel) (zone string, ok bool)
}

// NewRateCardPricer is the pricer for a carrier's card: a card with Type "zone" is a
// [ZoneRateCard] for any carrier; otherwise Bosta, J&T and SideUp use their own contract
// arithmetic. False when the card is empty or the carrier has no arithmetic of its own.
func NewRateCardPricer(carrier CarrierID, card RateCard) (RateCardPricer, bool) {
	if card.IsEmpty() {
		return nil, false
	}
	if card.Type == "zone" {
		return &ZoneRateCard{Card: card, Carrier: carrier}, true
	}
	switch carrier {
	case Bosta:
		return &BostaRateCard{Card: card}, true
	case Jnt:
		return &JntRateCard{Card: card}, true
	case SideUp:
		return &SideUpRateCard{Card: card}, true
	}
	return nil, false
}

// BostaRateCard is Bosta's contract: a flat price per zone (1–7) and kind up to max_weight_kg,
// plus the parcel's size fee, COD (free up to a threshold, a percent of the amount above it),
// insurance (a percent of the declared value, clamped to a minimum and maximum, covering up to
// insurance_cover), the allow-open-on-delivery fee, and VAT on all of it.
//
// TODO(bosta): the contract gives no price above max_weight_kg (20 kg); such a parcel is not
// priced ("over_weight") until Bosta states one.
type BostaRateCard struct{ Card RateCard }

// ZoneOptions are the zone ids Bosta's contract has, in order.
func (BostaRateCard) ZoneOptions() []string { return []string{"1", "2", "3", "4", "5", "6", "7"} }

// ZoneFor is the card's zone for the parcel.
func (b *BostaRateCard) ZoneFor(p Parcel) (string, bool) { return b.Card.ZoneFor(p) }

// Quote prices the parcel.
func (b *BostaRateCard) Quote(p Parcel) Quote {
	zone, ok := b.Card.ZoneFor(p)
	if !ok {
		return UnavailableQuote(Bosta, "not_served", "", "")
	}
	if float64(p.WeightGrams) > b.Card.fee("max_weight_kg")*1000 {
		return UnavailableQuote(Bosta, "over_weight", "", zone)
	}
	price, ok := b.Card.rate(string(p.Kind.orForward()), zone)
	if !ok {
		return UnavailableQuote(Bosta, "no_price", "", zone)
	}
	cod := p.CashOnDelivery.Minor - minor(b.Card.fee("cod_free_up_to"))
	if cod < 0 {
		cod = 0
	}
	var insurance, open int64
	if p.Insure {
		insurance = b.insurance(p.DeclaredValue.Minor)
	}
	if p.AllowOpen {
		open = minor(b.Card.fee("open_fee"))
	}
	lines := Lines{
		{"shipping", minor(price)},
		{"size", minor(b.Card.fee("size_" + string(p.Size)))},
		{"cod", percentOf(cod, b.Card.fee("cod_percent"))},
		{"insurance", insurance},
		{"open", open},
	}
	lines = append(lines, Line{"vat", percentOf(lines.Sum(), b.Card.fee("vat_percent"))})
	return PricedQuote(Bosta, lines, p.DeclaredValue.Currency, zone, !p.SizeKnown || !p.WeightKnown, "")
}

func (b *BostaRateCard) insurance(declared int64) int64 {
	covered := min(declared, minor(b.Card.fee("insurance_cover")))
	fee := percentOf(covered, b.Card.fee("insurance_percent"))
	return min(max(fee, minor(b.Card.fee("insurance_min"))), minor(b.Card.fee("insurance_max")))
}

// JntRateCard is J&T's contract: per zone (same city, 1–4) a first-kg price plus one per extra
// kg, partial kilograms rounded up; RTO, delivery return and exchange as a percent of that; a
// postal fee (percent of the shipping); COD a fixed fee up to a threshold and a percent of the
// whole amount above it, refused above cod_max; insurance a percent of the declared value up to
// insurance_cover; VAT on all of it.
type JntRateCard struct{ Card RateCard }

// ZoneOptions are the zone ids J&T's contract has, in order.
func (JntRateCard) ZoneOptions() []string { return []string{"same_city", "1", "2", "3", "4"} }

// ZoneFor is the card's zone for the parcel.
func (j *JntRateCard) ZoneFor(p Parcel) (string, bool) { return j.Card.ZoneFor(p) }

// Quote prices the parcel.
func (j *JntRateCard) Quote(p Parcel) Quote {
	zone, ok := j.Card.ZoneFor(p)
	if !ok {
		return UnavailableQuote(Jnt, "not_served", "", "")
	}
	cod := p.CashOnDelivery.Minor
	if cod > minor(j.Card.fee("cod_max")) {
		return UnavailableQuote(Jnt, "cod_over_limit", "", zone)
	}
	first, ok := j.Card.rate(zone, "first_kg")
	if !ok {
		return UnavailableQuote(Jnt, "no_price", "", zone)
	}
	extra, _ := j.Card.rate(zone, "extra_kg")
	base := minor(first) + (kilos(p.WeightGrams)-1)*minor(extra)
	shipping := percentOf(base, j.kindPercent(p.Kind))

	var codFee, insurance int64
	switch {
	case cod <= 0:
	case cod <= minor(j.Card.fee("cod_fixed_up_to")):
		codFee = minor(j.Card.fee("cod_fixed"))
	default:
		codFee = percentOf(cod, j.Card.fee("cod_percent"))
	}
	if p.Insure {
		insurance = percentOf(min(p.DeclaredValue.Minor, minor(j.Card.fee("insurance_cover"))), j.Card.fee("insurance_percent"))
	}
	lines := Lines{
		{"shipping", shipping},
		{"postal", percentOf(shipping, j.Card.fee("postal_percent"))},
		{"cod", codFee},
		{"insurance", insurance},
	}
	lines = append(lines, Line{"vat", percentOf(lines.Sum(), j.Card.fee("vat_percent"))})
	return PricedQuote(Jnt, lines, p.DeclaredValue.Currency, zone, !p.WeightKnown, "")
}

func (j *JntRateCard) kindPercent(kind ShipmentKind) float64 {
	switch kind.orForward() {
	case KindRto:
		return j.Card.fee("rto_percent")
	case KindReturnPickup:
		return j.Card.fee("return_percent")
	case KindExchange:
		return j.Card.fee("exchange_percent")
	}
	return 100
}

// SideUpRateCard is SideUp's price list (portal → Pricing & Rates, the merchant's tier): one row
// per courier, one price per SideUp zone, VAT on top. COD is free up to a threshold and a percent
// of the whole amount above it (FedEx: its own threshold and a minimum); the first kilograms are
// free, then a fee per extra kg (Aramex its own). A courier the list doesn't price is
// unavailable, and so is any kind other than a forward delivery: the list states no return prices.
type SideUpRateCard struct{ Card RateCard }

// ZoneOptions are the price list's columns, in its order.
func (SideUpRateCard) ZoneOptions() []string {
	return []string{"cairo_giza", "alexandria", "canal", "delta", "central", "upper", "borders", "red_sea"}
}

// ZoneFor is the card's zone for the parcel.
func (s *SideUpRateCard) ZoneFor(p Parcel) (string, bool) { return s.Card.ZoneFor(p) }

// Quote is the cheapest courier: what a single price for SideUp means.
func (s *SideUpRateCard) Quote(p Parcel) Quote {
	quotes := s.Quotes(p)
	var best *Quote
	for i := range quotes {
		if !quotes[i].Available {
			continue
		}
		if best == nil || quotes[i].Lines.Sum() < best.Lines.Sum() {
			best = &quotes[i]
		}
	}
	if best != nil {
		return *best
	}
	return quotes[0]
}

// Quotes is one quote per courier SideUp books ([CarrierID.Couriers]), in that order.
func (s *SideUpRateCard) Quotes(p Parcel) []Quote {
	couriers := SideUp.Couriers()
	quotes := make([]Quote, 0, len(couriers))
	for _, courier := range couriers {
		quotes = append(quotes, s.quoteFor(courier, p))
	}
	return quotes
}

func (s *SideUpRateCard) quoteFor(courier string, p Parcel) Quote {
	zone, ok := s.Card.ZoneFor(p)
	if !ok {
		return UnavailableQuote(SideUp, "not_served", courier, "")
	}
	price, ok := s.Card.rate(courier, zone)
	if p.Kind.orForward() != KindForward || !ok {
		return UnavailableQuote(SideUp, "no_price", courier, zone)
	}
	extraKg := s.Card.fee("extra_kg_fee")
	if courier == "aramex" {
		extraKg = s.Card.fee("aramex_extra_kg_fee")
	}
	extra := kilos(p.WeightGrams) - int64(s.Card.fee("free_kg"))
	if extra < 0 {
		extra = 0
	}
	lines := Lines{
		{"shipping", minor(price) + extra*minor(extraKg)},
		{"cod", s.codFee(courier, p.CashOnDelivery.Minor)},
	}
	lines = append(lines, Line{"vat", percentOf(lines.Sum(), s.Card.fee("vat_percent"))})
	return PricedQuote(SideUp, lines, p.DeclaredValue.Currency, zone, !p.WeightKnown, courier)
}

func (s *SideUpRateCard) codFee(courier string, cod int64) int64 {
	fedex := courier == "fedex"
	threshold := "cod_free_up_to"
	if fedex {
		threshold = "fedex_cod_free_up_to"
	}
	if cod <= minor(s.Card.fee(threshold)) {
		return 0
	}
	fee := percentOf(cod, s.Card.fee("cod_percent"))
	if fedex {
		return max(fee, minor(s.Card.fee("fedex_cod_min")))
	}
	return fee
}

// ZoneRateCard is the common shape of an Egyptian courier contract, for any carrier (a
// config-only one too): a price per zone covering the first free_kg, a fee per extra kg, COD
// (fixed and/or a percent above a free threshold), insurance (a percent of the declared value,
// optional minimum), and VAT on all of it.
//
//	Type:  "zone",
//	Rates: {"1": 70, "2": 85}                                   // forward only
//	    or {"forward": {"1": 70}, "rto": {"1": 50}}              // per ShipmentKind
//	Fees:  free_kg, extra_kg_fee, max_weight_kg, cod_fixed, cod_free_up_to, cod_percent,
//	       insurance_percent, insurance_min, vat_percent
type ZoneRateCard struct {
	Card    RateCard
	Carrier CarrierID
}

// ZoneFor is the card's zone for the parcel.
func (z *ZoneRateCard) ZoneFor(p Parcel) (string, bool) { return z.Card.ZoneFor(p) }

// Quote prices the parcel.
func (z *ZoneRateCard) Quote(p Parcel) Quote {
	zone, ok := z.Card.ZoneFor(p)
	if !ok {
		return UnavailableQuote(z.Carrier, "not_served", "", "")
	}
	if maxKg := z.Card.fee("max_weight_kg"); maxKg > 0 && float64(p.WeightGrams) > maxKg*1000 {
		return UnavailableQuote(z.Carrier, "over_weight", "", zone)
	}
	price, ok := z.priceFor(p, zone)
	if !ok {
		return UnavailableQuote(z.Carrier, "no_price", "", zone)
	}
	extraKg := max(0, kilos(p.WeightGrams)-max(1, int64(z.Card.fee("free_kg"))))
	codAbove := max(0, p.CashOnDelivery.Minor-minor(z.Card.fee("cod_free_up_to")))
	var insurance, codFee, insuranceLine int64
	if p.Insure {
		insurance = percentOf(p.DeclaredValue.Minor, z.Card.fee("insurance_percent"))
	}
	if p.CashOnDelivery.Minor > 0 {
		codFee = minor(z.Card.fee("cod_fixed")) + percentOf(codAbove, z.Card.fee("cod_percent"))
	}
	if p.Insure && insurance > 0 {
		insuranceLine = max(insurance, minor(z.Card.fee("insurance_min")))
	}
	lines := Lines{
		{"shipping", minor(price)},
		{"weight", minor(float64(extraKg) * z.Card.fee("extra_kg_fee"))},
		{"cod", codFee},
		{"insurance", insuranceLine},
	}
	lines = append(lines, Line{"vat", percentOf(lines.Sum(), z.Card.fee("vat_percent"))})
	return PricedQuote(z.Carrier, lines, p.DeclaredValue.Currency, zone, !p.WeightKnown, "")
}

func (z *ZoneRateCard) priceFor(p Parcel, zone string) (float64, bool) {
	byKind := false
	for _, v := range z.Card.Rates {
		if _, isMap := toGenericMap(v); isMap {
			byKind = true
		}
		break
	}
	if byKind {
		return z.Card.rate(string(p.Kind.orForward()), zone)
	}
	if p.Kind.orForward() != KindForward {
		return 0, false
	}
	return z.Card.rate(zone)
}

func toGenericMap(v any) (map[string]any, bool) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	decoded, _ := decodeJSON(raw)
	m, ok := decoded.(map[string]any)
	return m, ok
}

var nonWord = regexp.MustCompile(`[^\p{L}\p{N}]+`)

// NormalizeTown is a town's name for matching, in either language and however it was typed:
// "El-Obour City", "مدينة العبور" and "obour" all read "obour"/"عبور". It drops the article,
// "city" and hamza forms.
func NormalizeTown(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	name = strings.NewReplacer("أ", "ا", "إ", "ا", "آ", "ا", "ة", "ه", "ى", "ي", "ـ", "").Replace(name)
	name = nonWord.ReplaceAllString(name, " ")
	var words []string
	for _, word := range strings.Split(name, " ") {
		switch word {
		case "", "el", "al", "city", "madinat", "مدينه":
			continue
		}
		if utf8.RuneCountInString(word) > 3 && strings.HasPrefix(word, "ال") {
			word = string([]rune(word)[2:])
		}
		words = append(words, word)
	}
	return strings.Join(words, " ")
}

// ParseCityZones reads a towns text box (for an admin form), one zone per line:
// "2: Obour, العبور, Badr".
func ParseCityZones(text string) []CityZone {
	var rows []CityZone
	for _, line := range regexp.MustCompile(`\r\n|\r|\n`).Split(text, -1) {
		zone, names, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		zone = strings.TrimSpace(zone)
		var kept []string
		for _, name := range strings.FieldsFunc(names, func(r rune) bool { return r == ',' || r == '،' }) {
			if name = strings.TrimSpace(name); name != "" {
				kept = append(kept, name)
			}
		}
		if zone != "" && len(kept) > 0 {
			rows = append(rows, CityZone{Zone: zone, Names: kept})
		}
	}
	return rows
}

// FormatCityZones writes rows back as the text ParseCityZones reads.
func FormatCityZones(rows []CityZone) string {
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, row.Zone+": "+strings.Join(row.Names, ", "))
	}
	return strings.Join(lines, "\n")
}
