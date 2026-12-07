package couriers_test

import (
	"fmt"

	couriers "github.com/deva7mad/couriers-eg-go"
)

func ExampleTrackingStatus_Label() {
	fmt.Println(couriers.StatusOutForDelivery.Label(couriers.Arabic))
	fmt.Println(couriers.Qalyubia.Label(couriers.English))
	fmt.Println(couriers.Translate(couriers.Arabic, "errors.carrier_refused"))
	// Output:
	// خرجت للتسليم
	// Qalyubia
	// رفضت شركة الشحن الحجز.
}

func ExampleEGP() {
	price := couriers.EGP(10716)
	fmt.Println(price.Format(couriers.English), price.Decimal())
	// Output: EGP 107.16 107.16
}

func ExampleNewRateCardPricer() {
	card := couriers.RateCard{
		Type:      "zone",
		Rates:     map[string]any{"1": 60, "2": 80},
		Fees:      map[string]float64{"free_kg": 1, "extra_kg_fee": 5, "cod_fixed": 5, "cod_free_up_to": 1000, "cod_percent": 1, "insurance_percent": 1, "vat_percent": 14},
		Zones:     map[couriers.Governorate]string{"cairo": "1", "giza": "1", "damietta": "2", "north_sinai": ""},
		CityZones: []couriers.CityZone{{Zone: "2", Names: []string{"Obour", "العبور"}}},
	}
	pricer, _ := couriers.NewRateCardPricer("acme", card)

	quote := pricer.Quote(couriers.Parcel{
		Governorate: couriers.Qalyubia, Localities: []string{"مدينة العبور"},
		WeightGrams: 1500, WeightKnown: true, Size: couriers.SizeMedium, SizeKnown: true,
		DeclaredValue: couriers.EGP(40000), CashOnDelivery: couriers.EGP(47500), Insure: true,
	})
	total, _ := quote.Total()
	fmt.Println(total.Format(couriers.English), quote.Zone, quote.Lines)
	// Output: EGP 107.16 2 [{shipping 8000} {weight 500} {cod 500} {insurance 400} {vat 1316}]
}
