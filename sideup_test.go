package couriers

import (
	"context"
	"strings"
	"testing"
)

// SideUp's Merchant API as the adapter speaks it: SideUp's own area id for the shopper's town (or
// the governorate's own area), the waybill note and the cash to collect, the courier by SideUp's
// name, its validation messages back to the admin, tracking by the order's id, cancelling.

const sideUpPath = "/api/merchants"

func sideUpProviderFor(t *testing.T, api *fakeAPI) Provider {
	t.Helper()
	client := New(Config{Carriers: map[CarrierID]CarrierConfig{SideUp: {Sandbox: Settings{"base_url": api.URL(sideUpPath), "api_token": "sideup-token"}}}})
	return mustCarrier(t, client, SideUp)
}

// fakeDamiettaAreas is Damietta's areas as GET /city/10/areas answers them (live, 2026-11-24).
func fakeDamiettaAreas(api *fakeAPI) {
	api.on(sideUpPath+"/city/10/areas", 200, map[string]any{"data": []any{
		map[string]any{"id": 54, "name": "دمياط", "zone": map[string]any{"id": 55, "name": "delta"}},
		map[string]any{"id": 206, "name": "الزرقا", "zone": map[string]any{"id": 55, "name": "delta"}},
		map[string]any{"id": 207, "name": "دمياط الجديدة", "zone": map[string]any{"id": 55, "name": "delta"}},
	}})
}

func sideUpRequest(governorate, locality, courier string) ShipmentRequest {
	return ShipmentRequest{
		Reference: "ORD-1-1", ReceiverName: "Layla", ReceiverPhone: "+201000000000",
		AddressLine: "12 Nile St", City: "Damietta", Governorate: governorate, Description: "2 × Vase", Pieces: 2,
		CashOnDelivery: EGP(47500), DeclaredValue: EGP(40000), Fragile: true, Insure: true,
		WaybillNote: "FRAGILE - GLASS", Locality: locality, WeightGrams: 1500, Courier: courier,
	}
}

func TestSideUpABookingNamesSideUpsAreaForTheTownAndSendsGlassCashAndALocalPhone(t *testing.T) {
	api := newFakeAPI(t)
	fakeDamiettaAreas(api)
	// the live answer (order 1205059): `order_id`, no tracking code yet
	api.on(sideUpPath+"/order/store", 200, map[string]any{"data": map[string]any{"order_id": 1205059, "payment_link": nil, "shipment_code": "ORD-1-1", "tracking_code": nil, "cod_limit_exceeded": false}, "status": map[string]any{"code": 200, "message": nil}})

	booked, err := sideUpProviderFor(t, api).CreateShipment(context.Background(), sideUpRequest("damietta", "الزرقاء", ""))
	if err != nil {
		t.Fatal(err)
	}

	equal(t, booked.ExternalID, "1205059", "external id")
	equal(t, booked.TrackingNumber, "ORD-1-1", "tracking")
	sent := api.only("/order/store")
	body := sent.JSON(t)
	equal(t, sent.Header.Get("Authorization"), "Bearer sideup-token", "auth")
	equal(t, body["area_id"], any(206.0), "area")
	equal(t, body["phone"], any("01000000000"), "local phone")
	equal(t, body["total_cash_collection"], any(475.0), "cash")
	equal(t, body["zero_cash_collection"], any(false), "zero cash")
	equal(t, body["weight"], any(1.5), "weight")
	equal(t, strings.HasPrefix(body["item_description"].(string), "FRAGILE"), true, "fragile note first")
	equal(t, body["shipment_code"], any("ORD-1-1"), "shipment code")
	_, hasCourier := body["courier"]
	equal(t, hasCourier, false, "no courier")
}

func TestSideUpATownItDoesNotListGoesToTheGovernoratesOwnAreaWithTheCouriersName(t *testing.T) {
	api := newFakeAPI(t)
	fakeDamiettaAreas(api)
	api.on(sideUpPath+"/order/store", 200, map[string]any{"status": 200, "data": map[string]any{"id": 1, "shipment_code": "ORD-1-1"}})

	booked, err := sideUpProviderFor(t, api).CreateShipment(context.Background(), sideUpRequest("damietta", "كفر المياسرة", "jnt"))
	if err != nil {
		t.Fatal(err)
	}

	equal(t, booked.TrackingNumber, "ORD-1-1", "tracking")
	body := api.only("/order/store").JSON(t)
	equal(t, body["area_id"], any(54.0), "governorate's own area")
	equal(t, body["courier"], any("Jt"), "SideUp's courier name")
}

func TestSideUpNoMatchingAreaRefusesTheBookingWithoutSendingIt(t *testing.T) {
	api := newFakeAPI(t)
	api.on(sideUpPath+"/city/30/areas", 200, map[string]any{"data": []any{map[string]any{"id": 12, "name": "مدينة نصر"}}})

	_, err := sideUpProviderFor(t, api).CreateShipment(context.Background(), sideUpRequest("giza", "Unknown town", ""))

	ce := carrierErr(t, err)
	equal(t, ce.Transient, false, "transient")
	equal(t, ce.Code, CodeRefused, "code")
	equal(t, len(api.sent("/order/store")), 0, "nothing booked")
}

func TestSideUpsRefusalsReachTheAdmin(t *testing.T) {
	cases := map[string]struct {
		status int
		body   map[string]any
		want   string
	}{
		"validation messages":     {422, map[string]any{"status": 422, "message": "Validation failed", "errors": map[string]any{"phone": []any{"The phone field is required."}}}, "The phone field is required."},
		"an account refusal":      {403, map[string]any{"code": "agreements_required", "error": "Accept the SIDEUP platform agreement first.", "status": map[string]any{"code": 403, "message": "Accept the SIDEUP platform agreement first."}, "missing": []any{"platform_agreement"}}, "Accept the SIDEUP platform agreement first."},
		"a route it cannot price": {400, map[string]any{"data": []any{"zone not Found , 3 from area: El Zarqa to area: El Zarqa"}, "status": map[string]any{"code": 400, "message": nil}}, "zone not Found"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			api := newFakeAPI(t)
			fakeDamiettaAreas(api)
			api.on(sideUpPath+"/order/store", tc.status, tc.body)

			_, err := sideUpProviderFor(t, api).CreateShipment(context.Background(), sideUpRequest("damietta", "", ""))

			ce := carrierErr(t, err)
			if !strings.Contains(ce.Message, tc.want) {
				t.Errorf("message %q does not contain %q", ce.Message, tc.want)
			}
		})
	}
}

func TestSideUpTrackingReadsThisOrdersStatusFromTheOrderList(t *testing.T) {
	api := newFakeAPI(t)
	api.on(sideUpPath+"/order", 200, map[string]any{"status": 200, "data": map[string]any{"items": []any{
		map[string]any{"id": 7, "shipment_code": "ORD-1-10", "status": "Delivered"},
		map[string]any{"id": 90341, "shipment_code": "ORD-1-1", "status": "To Be Delivered", "courier_track_code": "JEG000590469922"},
	}}})

	update, err := sideUpProviderFor(t, api).Track(context.Background(), "ORD-1-1", "90341")
	if err != nil {
		t.Fatal(err)
	}

	equal(t, update.CarrierStatus, "To Be Delivered", "carrier status")
	equal(t, update.Status, StatusInTransit, "status")
	equal(t, strings.Contains(api.only("/order").RawQuery, "keyword=ORD-1-1"), true, "searched by keyword")
}

func TestSideUpCancellingPostsToTheOrdersCancelAndARefusalIsNotRetried(t *testing.T) {
	api := newFakeAPI(t)
	api.on(sideUpPath+"/orders/90341/cancelNormalOrder", 200, map[string]any{"status": 200, "data": []any{}})
	api.on(sideUpPath+"/orders/5/cancelNormalOrder", 400, map[string]any{"status": 400, "message": "Order already picked"})
	sideup := sideUpProviderFor(t, api)

	if err := sideup.Cancel(context.Background(), "ORD-1-1", "90341"); err != nil {
		t.Fatal(err)
	}
	equal(t, api.only("/orders/90341/cancelNormalOrder").Method, "POST", "method")

	ce := carrierErr(t, sideup.Cancel(context.Background(), "ORD-1-2", "5"))
	equal(t, ce.Transient, false, "not retried")
	equal(t, strings.Contains(ce.Message, "Order already picked"), true, "reason")
}

func TestSideUpQuotesOneQuotePerCourierFromItsPriceList(t *testing.T) {
	client := New(Config{RateCards: map[CarrierID]RateCard{SideUp: loadRateCards(t)["sideup"]}})

	quotes, err := mustCarrier(t, client, SideUp).Quote(context.Background(), testParcel(Damietta, cod(100000)))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, len(quotes), 6, "one per courier")
	equal(t, quotes[1].Key(), "sideup:jnt", "key")
}
