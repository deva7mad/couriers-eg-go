package couriers

import (
	"context"
	"encoding/base64"
	"testing"
	"time"
)

// Bosta's API as the adapter speaks it: Bosta's district for the shopper's town, the cash and the
// fragile note, the label PDF, and the courier's visit (pickups). Payloads as in Bosta's spec.

func bostaProviderFor(t *testing.T, api *fakeAPI, shared Settings) Provider {
	t.Helper()
	client := New(Config{Carriers: map[CarrierID]CarrierConfig{Bosta: {Sandbox: Settings{"base_url": api.URL("/api/v2"), "api_key": "bosta-key"}, Shared: shared}}})
	return mustCarrier(t, client, Bosta)
}

func fakeBostaLookups(api *fakeAPI) {
	api.on("/api/v2/cities", 200, map[string]any{"success": true, "data": map[string]any{"list": []any{
		map[string]any{"_id": "city-cairo", "code": "EG-01", "name": "Cairo"},
		map[string]any{"_id": "city-giza", "code": "EG-25", "name": "Giza"},
	}}})
	api.on("/api/v2/cities/city-cairo/districts", 200, map[string]any{"success": true, "data": []any{
		map[string]any{"districtId": "d-airport", "districtName": "Cairo Airport", "districtOtherName": "مطار القاهرة", "zoneName": "Heliopolis", "dropOffAvailability": true},
		map[string]any{"districtId": "d-zamalek", "districtName": "Zamalek", "districtOtherName": "الزمالك", "zoneName": "Zamalek", "dropOffAvailability": true},
		map[string]any{"districtId": "d-nozha", "districtName": "New Nozha", "districtOtherName": "النزهه الجديده (جوزيف تيتو)", "zoneName": "Nozha", "dropOffAvailability": true},
		map[string]any{"districtId": "d-closed", "districtName": "Closed Town", "dropOffAvailability": false},
	}})
}

func bostaRequest(locality, area string) ShipmentRequest {
	return ShipmentRequest{
		Reference: "ORD-1001", ReceiverName: "Layla Hassan", ReceiverPhone: "01012345678", AddressLine: "12 Nile St",
		Building: "4", Area: area, City: "Cairo", Governorate: "cairo", Description: "2 × Vase", Pieces: 1,
		CashOnDelivery: EGP(47500), DeclaredValue: EGP(40000), Fragile: true, WaybillNote: "FRAGILE", Locality: locality,
		AllowOpen: true, PhotoURLs: []string{"https://shop.test/vase.jpg"},
	}
}

func TestBostaABookingNamesBostasDistrictAndSendsTheCashAndTheNote(t *testing.T) {
	api := newFakeAPI(t)
	fakeBostaLookups(api)
	api.on("/api/v2/deliveries", 200, map[string]any{"success": true, "data": map[string]any{"_id": "del-1", "trackingNumber": "7234"}})

	booked, err := bostaProviderFor(t, api, nil).CreateShipment(context.Background(), bostaRequest("النزهة الجديدة", ""))
	if err != nil {
		t.Fatal(err)
	}

	equal(t, booked.TrackingNumber, "7234", "tracking")
	equal(t, booked.ExternalID, "del-1", "external id")
	sent := api.only("/api/v2/deliveries")
	body := sent.JSON(t)
	address := body["dropOffAddress"].(map[string]any)
	receiver := body["receiver"].(map[string]any)
	equal(t, sent.RawQuery, "apiVersion=1", "api version")
	equal(t, sent.Header.Get("Authorization"), "bosta-key", "bare key")
	equal(t, address["districtId"], any("d-nozha"), "district, bracketed aside ignored")
	equal(t, address["buildingNumber"], any("4"), "building")
	_, hasFloor := address["floor"]
	equal(t, hasFloor, false, "no empty floor")
	equal(t, receiver["firstName"], any("Layla"), "first name")
	equal(t, receiver["lastName"], any("Hassan"), "last name")
	equal(t, body["cod"], any(475.0), "cash")
	equal(t, body["type"], any(10.0), "deliver")
	equal(t, body["notes"], any("FRAGILE / "+BostaAllowOpenNote), "notes")
	equal(t, body["allowToOpenPackage"], any(true), "allow open")
	equal(t, body["businessReference"], any("ORD-1001"), "reference")
	equal(t, body["goodsInfo"].(map[string]any)["amount"], any(400.0), "declared value")
}

func TestBostaAnUnmatchedTownGoesAsADistrictNameAndTheLookupsAreCached(t *testing.T) {
	api := newFakeAPI(t)
	fakeBostaLookups(api)
	api.on("/api/v2/deliveries", 200, map[string]any{"success": true, "data": map[string]any{"_id": "del-2", "trackingNumber": "7235"}})
	bosta := bostaProviderFor(t, api, nil)

	for _, town := range []string{"Cairo", "Closed Town"} {
		if _, err := bosta.CreateShipment(context.Background(), bostaRequest(town, "")); err != nil {
			t.Fatal(err)
		}
	}

	first := api.sent("/api/v2/deliveries")[0].JSON(t)["dropOffAddress"].(map[string]any)
	equal(t, first["districtName"], any("Cairo"), "not a partial match of Cairo Airport")
	equal(t, first["cityId"], any("city-cairo"), "city id")
	equal(t, len(api.sent("/api/v2/cities")), 1, "cities fetched once")
	equal(t, len(api.sent("/districts")), 1, "districts fetched once")
}

func TestBostaARefusalCarriesBostasMessage(t *testing.T) {
	api := newFakeAPI(t)
	fakeBostaLookups(api)
	api.on("/api/v2/deliveries", 400, map[string]any{"success": false, "message": "Invalid phone number", "errorCode": 1053})

	_, err := bostaProviderFor(t, api, nil).CreateShipment(context.Background(), bostaRequest("Zamalek", ""))

	ce := carrierErr(t, err)
	equal(t, ce.Message, "bosta create: Invalid phone number", "message")
	equal(t, ce.Transient, false, "transient")
}

func TestBostaTheLabelIsTheBase64PDFInData(t *testing.T) {
	api := newFakeAPI(t)
	api.on("/api/v2/deliveries/mass-awb", 200, map[string]any{"success": true, "data": base64.StdEncoding.EncodeToString([]byte("%PDF-1.4 awb"))})

	label, err := bostaProviderFor(t, api, nil).Label(context.Background(), "7234", "")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, string(label.Contents), "%PDF-1.4 awb", "pdf")
	equal(t, api.only("/mass-awb").JSON(t)["requestedAwbType"], any("A6"), "A6")
}

func TestBostaPickupsAskTheCourierToComeAndAVisitCalledOffReadsCancelled(t *testing.T) {
	api := newFakeAPI(t)
	api.on("/api/v2/pickups/available-dates", 200, map[string]any{"success": true, "data": []any{"2026-12-08", "2026-12-09"}})
	api.on("/api/v2/pickup-locations", 200, map[string]any{"success": true, "data": map[string]any{"list": []any{
		map[string]any{"_id": "loc-2", "isDefault": false}, map[string]any{"_id": "loc-1", "isDefault": true},
	}}})
	api.on("/api/v2/pickups", 200, map[string]any{"success": true, "data": map[string]any{"_id": "pk-1", "state": "Requested", "scheduledDate": "2026-12-08T00:00:00.000Z", "scheduledTimeSlot": "10:00 to 13:00"}})
	api.on("/api/v2/pickups/pk-1", 400, map[string]any{"success": false, "message": "Pickup request with id: pk-1 is not found."})
	bosta := bostaProviderFor(t, api, nil)
	pickups, ok := bosta.(PickupScheduler)
	if !ok {
		t.Fatal("bosta schedules pickups")
	}
	ctx := context.Background()

	dates, err := pickups.PickupDates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	state, err := pickups.RequestPickup(ctx, PickupRequest{Date: dates[0], ContactName: "Store", ContactPhone: "01000000000", Parcels: 3, TrackingNumbers: []string{"7234"}, Fragile: true})
	if err != nil {
		t.Fatal(err)
	}
	gone, err := pickups.Pickup(ctx, "pk-1")
	if err != nil {
		t.Fatal(err)
	}

	equal(t, len(dates), 2, "dates")
	equal(t, dates[0].Format(time.DateOnly), "2026-12-08", "first date")
	equal(t, state.ID, "pk-1", "id")
	equal(t, state.Status, PickupRequested, "requested")
	equal(t, state.TimeSlot, "10:00 to 13:00", "slot")
	body := api.only("/api/v2/pickups").JSON(t)
	equal(t, body["businessLocationId"], any("loc-1"), "default location")
	equal(t, body["scheduledDate"], any("2026-12-08"), "day")
	equal(t, body["hasFragileItems"], any(true), "fragile")
	equal(t, gone.Status, PickupCancelled, "deleted reads cancelled")
}

func TestBostaPickupDatesInTheirWrittenForms(t *testing.T) {
	b := &bostaProvider{NewBaseProvider(CarrierDeps{Name: Bosta})}
	for text, want := range map[string]string{
		"2026-12-08":               "2026-12-08",
		"2026-12-08T00:00:00.000Z": "2026-12-08",
		"12-08-2026, 03:00:00":     "2026-12-08",
	} {
		got, ok := b.pickupDate(text)
		equal(t, ok, true, text)
		equal(t, got.Format(time.DateOnly), want, text)
	}
	_, ok := b.pickupDate("someday")
	equal(t, ok, false, "unreadable")
}
