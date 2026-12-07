package couriers

import (
	"reflect"
	"testing"
)

// The contracts' arithmetic, against the contract prices in testdata/rate_cards.json: every line
// in piastres, VAT on top, zones by governorate and by town. Same fixture numbers and same
// expected piastres as the PHP package's RateCardTest.

type parcelOptions struct {
	localities  []string
	grams       int
	weightKnown bool
	size        ParcelSize
	cod         int64
	declared    int64
	insure      bool
	allowOpen   bool
	kind        ShipmentKind
}

func testParcel(g Governorate, opts ...func(*parcelOptions)) Parcel {
	o := parcelOptions{grams: 1000, weightKnown: true, size: SizeMedium, insure: true, kind: KindForward}
	for _, opt := range opts {
		opt(&o)
	}
	return Parcel{
		Governorate: g, Localities: o.localities, WeightGrams: o.grams, WeightKnown: o.weightKnown,
		Size: o.size, SizeKnown: true, DeclaredValue: EGP(o.declared), CashOnDelivery: EGP(o.cod),
		Insure: o.insure, AllowOpen: o.allowOpen, Kind: o.kind,
	}
}

func towns(names ...string) func(*parcelOptions) {
	return func(o *parcelOptions) { o.localities = names }
}
func grams(g int) func(*parcelOptions)          { return func(o *parcelOptions) { o.grams = g } }
func cod(minor int64) func(*parcelOptions)      { return func(o *parcelOptions) { o.cod = minor } }
func declared(minor int64) func(*parcelOptions) { return func(o *parcelOptions) { o.declared = minor } }
func size(s ParcelSize) func(*parcelOptions)    { return func(o *parcelOptions) { o.size = s } }
func kind(k ShipmentKind) func(*parcelOptions)  { return func(o *parcelOptions) { o.kind = k } }
func uninsured() func(*parcelOptions)           { return func(o *parcelOptions) { o.insure = false } }
func allowOpen() func(*parcelOptions)           { return func(o *parcelOptions) { o.allowOpen = true } }
func weightUnknown() func(*parcelOptions)       { return func(o *parcelOptions) { o.weightKnown = false } }
func lines(pairs ...any) Lines {
	var out Lines
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, Line{pairs[i].(string), int64(pairs[i+1].(int))})
	}
	return out
}

func assertLines(t *testing.T, got, want Lines) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("lines: got %v, want %v", got, want)
	}
}

func total(t *testing.T, q Quote) int64 {
	t.Helper()
	m, ok := q.Total()
	if !ok {
		t.Fatalf("quote is unavailable: %s", q.Reason)
	}
	return m.Minor
}

func bostaCard(t *testing.T) *BostaRateCard { return &BostaRateCard{Card: loadRateCards(t)["bosta"]} }
func jntCard(t *testing.T) *JntRateCard     { return &JntRateCard{Card: loadRateCards(t)["jnt"]} }
func sideUpCard(t *testing.T) *SideUpRateCard {
	return &SideUpRateCard{Card: loadRateCards(t)["sideup"]}
}

func TestBostaPricesACairoParcelWithTheInsuranceMinimumAndFreeCOD(t *testing.T) {
	// zone 1: 60; COD 1,500 is at the free threshold; 0.5% of 600 is 3, raised to the 4 minimum; VAT 14% of 64
	quote := bostaCard(t).Quote(testParcel(Cairo, cod(150000), declared(60000)))

	assertLines(t, quote.Lines, lines("shipping", 6000, "insurance", 400, "vat", 896))
	equal(t, total(t, quote), 7296, "total")
	equal(t, quote.Zone, "1", "zone")
}

func TestBostaAddsSizeCODAboveThresholdCappedInsuranceAndOpenOnDelivery(t *testing.T) {
	// zone 5: 90; large +4; COD 1% of the 1,500 above 1,500 = 15; insurance 0.5% of 5,000 = 25, capped at 12; open 6; VAT 14% of 127
	quote := bostaCard(t).Quote(testParcel(Qena, size(SizeLarge), cod(300000), declared(500000), allowOpen()))

	assertLines(t, quote.Lines, lines("shipping", 9000, "size", 400, "cod", 1500, "insurance", 1200, "open", 600, "vat", 1778))
	equal(t, total(t, quote), 14478, "total")
}

func TestBostaPricesAReturnKindFromItsOwnRow(t *testing.T) {
	rto := bostaCard(t).Quote(testParcel(Damietta, uninsured(), kind(KindRto)))
	pickup := bostaCard(t).Quote(testParcel(Damietta, uninsured(), kind(KindReturnPickup)))

	equal(t, rto.Lines.Get("shipping"), 6000, "rto shipping")
	equal(t, pickup.Lines.Get("shipping"), 8000, "return pickup shipping")
}

func TestBostaFindsTheZoneByTownBeforeGovernorate(t *testing.T) {
	cases := map[string]struct {
		governorate Governorate
		localities  []string
		zone        string
		served      bool
	}{
		"a town priced apart from its governorate":   {Qalyubia, []string{"El Obour City"}, "2", true},
		"the same town typed in Arabic":              {Qalyubia, []string{"مدينة العبور"}, "2", true},
		"a name that only starts like a listed town": {Giza, []string{"Badrashin"}, "1", true},
		"the North Coast inside Matrouh":             {Matrouh, []string{"الساحل الشمالي"}, "6", true},
		"Sharm El Sheikh in South Sinai":             {SouthSinai, []string{"Sharm El-Sheikh"}, "7", true},
		"the rest of South Sinai":                    {SouthSinai, []string{"Dahab"}, "", false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			zone, ok := bostaCard(t).ZoneFor(testParcel(tc.governorate, towns(tc.localities...)))
			equal(t, ok, tc.served, "served")
			equal(t, zone, tc.zone, "zone")
		})
	}
}

func TestBostaDoesNotPriceWhatItDoesNotServeOrIsOverItsWeight(t *testing.T) {
	equal(t, bostaCard(t).Quote(testParcel(NorthSinai)).Reason, "not_served", "north sinai")
	equal(t, bostaCard(t).Quote(testParcel(Cairo, grams(20001))).Reason, "over_weight", "20.001 kg")
}

func TestJntRoundsPartialKilosUpAndAddsPostalCODInsuranceAndVAT(t *testing.T) {
	// zone 2, 2.3 kg → 3 kg: 65 + 2 × 6 = 77; postal 10% = 7.70; COD 400 ≤ 400 → 4; insurance 1% of 1,000 = 10; VAT 14% of 98.70
	quote := jntCard(t).Quote(testParcel(Dakahlia, grams(2300), cod(40000), declared(100000)))

	assertLines(t, quote.Lines, lines("shipping", 7700, "postal", 770, "cod", 400, "insurance", 1000, "vat", 1382))
	equal(t, total(t, quote), 11252, "total")
}

func TestJntTakesOnePercentOfTheWholeCODAboveItsFixedFeeThreshold(t *testing.T) {
	equal(t, jntCard(t).Quote(testParcel(Cairo, cod(100000))).Lines.Get("cod"), 1000, "cod")
}

func TestJntInsuresOnlyUpToItsCover(t *testing.T) {
	// 1% of the 25,000 it covers, not of 50,000
	equal(t, jntCard(t).Quote(testParcel(Cairo, declared(5000000))).Lines.Get("insurance"), 25000, "insurance")
}

func TestJntRefusesCashAboveItsLimit(t *testing.T) {
	equal(t, jntCard(t).Quote(testParcel(Cairo, cod(2500001))).Reason, "cod_over_limit", "reason")
}

func TestJntPricesThePickupTownAsSameCityAndAnExchangeAt190Percent(t *testing.T) {
	sameCity := jntCard(t).Quote(testParcel(Dakahlia, towns("طلخا"), uninsured()))
	exchange := jntCard(t).Quote(testParcel(Cairo, uninsured(), kind(KindExchange)))

	equal(t, sameCity.Zone, "same_city", "zone")
	equal(t, sameCity.Lines.Get("shipping"), 5000, "same city shipping")
	equal(t, exchange.Lines.Get("shipping"), 10450, "exchange shipping")
}

func TestAPriceFromADefaultWeightOrSizeIsMarkedAsAnEstimate(t *testing.T) {
	equal(t, jntCard(t).Quote(testParcel(Cairo, weightUnknown())).Estimated, true, "default weight")
	equal(t, jntCard(t).Quote(testParcel(Cairo)).Estimated, false, "known weight")
}

func TestSideUpPricesEachCourierWithVATAndFreeCODUnderItsThreshold(t *testing.T) {
	// Delta (Damietta), 1 kg, COD 1,000 (free for all): PDC 85, J&T 75, FedEx 78.50, Aramex 90, each +14% VAT; Mylerz and SMSA unlisted
	quotes := sideUpCard(t).Quotes(testParcel(Damietta, cod(100000)))

	var couriers []string
	var totals []int64
	for _, q := range quotes {
		couriers = append(couriers, q.Courier)
		if m, ok := q.Total(); ok {
			totals = append(totals, m.Minor)
		} else {
			totals = append(totals, -1)
		}
	}
	if !reflect.DeepEqual(couriers, []string{"pdc", "jnt", "fedex", "aramex", "mylerz", "smsa"}) {
		t.Errorf("couriers: %v", couriers)
	}
	if !reflect.DeepEqual(totals, []int64{9690, 8550, 8949, 10260, -1, -1}) {
		t.Errorf("totals: %v", totals)
	}
	assertLines(t, quotes[0].Lines, lines("shipping", 8500, "vat", 1190))
	equal(t, quotes[0].Zone, "delta", "zone")
	equal(t, quotes[4].Reason, "no_price", "mylerz reason")
}

func TestSideUpChargesOnePercentCODAndExtraKilosPastTwo(t *testing.T) {
	// Cairo, 3.2 kg = 4 kg: 2 extra kg (J&T 8 each, Aramex 12 each); COD 3,000: 1% = 30
	quotes := sideUpCard(t).Quotes(testParcel(Cairo, grams(3200), cod(300000)))

	assertLines(t, quotes[1].Lines, lines("shipping", 9100, "cod", 3000, "vat", 1694))
	assertLines(t, quotes[3].Lines, lines("shipping", 11400, "cod", 3000, "vat", 2016))
}

func TestSideUpFedExChargesCODEarlierAndTakesItsMinimum(t *testing.T) {
	// COD 1,100: above FedEx's 1,000, 1% is 11, raised to its 12 minimum; the others still free up to 1,500
	quotes := sideUpCard(t).Quotes(testParcel(Cairo, cod(110000)))

	equal(t, quotes[2].Lines.Get("cod"), 1200, "fedex cod")
	equal(t, quotes[1].Lines.Get("cod"), 0, "jnt cod")
}

func TestSideUpPricesAnOuterCairoTownAsDeltaAndDoesNotServeNorthSinai(t *testing.T) {
	outer := sideUpCard(t).Quote(testParcel(Giza, towns("كرداسة")))
	sinai := sideUpCard(t).Quote(testParcel(NorthSinai))

	equal(t, outer.Zone, "delta", "outer zone")
	equal(t, sinai.Reason, "not_served", "sinai")
}

func TestSideUpStatesNoPriceForAReturn(t *testing.T) {
	quote := sideUpCard(t).Quote(testParcel(Cairo, kind(KindReturnPickup)))

	equal(t, quote.Available, false, "available")
	equal(t, quote.Reason, "no_price", "reason")
}

func TestTownNamesNormalizeInEitherLanguage(t *testing.T) {
	equal(t, NormalizeTown("El-Obour City"), "obour", "english")
	equal(t, NormalizeTown("مدينة العبور"), "عبور", "arabic")
	equal(t, NormalizeTown("obour"), "obour", "plain")
}

func TestCityZonesRoundTripThroughText(t *testing.T) {
	rows := ParseCityZones("2: Obour, العبور، Badr\nno colon here\n6: North Coast")
	want := []CityZone{{Zone: "2", Names: []string{"Obour", "العبور", "Badr"}}, {Zone: "6", Names: []string{"North Coast"}}}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("got %v", rows)
	}
	equal(t, FormatCityZones(rows), "2: Obour, العبور, Badr\n6: North Coast", "format")
}
