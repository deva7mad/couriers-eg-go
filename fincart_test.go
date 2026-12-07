package couriers

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// Fincart's API as the adapter speaks it: Fincart's own city and area names for the shopper's
// town, the default pickup location, the cash to collect, the courier's tracking number back, the
// label PDF, tracking by status and sub-status, cancelling, its `errors` back to the admin, and
// the token-authenticated status webhook.

func fincartProviderFor(t *testing.T, api *fakeAPI, shared Settings) Provider {
	t.Helper()
	all := Settings{"webhook_secret": "hook-secret"}
	for k, v := range shared {
		all[k] = v
	}
	base := "http://fincart.invalid"
	if api != nil {
		base = api.URL("")
	}
	client := New(Config{Carriers: map[CarrierID]CarrierConfig{Fincart: {Sandbox: Settings{"base_url": base, "api_token": "fincart-token"}, Shared: all}}})
	return mustCarrier(t, client, Fincart)
}

// fakeFincartLookups is GET /merchant/config/gov and GET /merchant/locations, shaped as the docs show them.
func fakeFincartLookups(api *fakeAPI) {
	api.on("/merchant/config/gov", 200, map[string]any{"status": "success", "msg": "Govs lookups", "body": map[string]any{"governorates": []any{
		map[string]any{"name": "Giza", "name_ar": "الجيزة", "areas": []any{map[string]any{"name_en": "Dokki - Dokki", "name_ar": "الدقي - الدقي", "label_en": "Dokki", "label_ar": "الدقي", "label": "Dokki"}}},
		map[string]any{"name": "Cairo", "name_ar": "القاهرة", "areas": []any{
			map[string]any{"name_en": "15 May - 15-May", "name_ar": "١٥ مايو - ١٥ مايو", "label_en": "15 May", "label_ar": "١٥ مايو", "label": "15 May"},
			map[string]any{"name_en": "Abdeen - Abdeen", "name_ar": "عابدين - عابدين", "label_en": "Abdeen", "label_ar": "عابدين", "label": "Abdeen"},
			map[string]any{"name_en": "Abdeen - Bab ElLouq", "name_ar": "عابدين - باب اللوق", "label_en": "Abdeen - Bab ElLouq", "label_ar": "عابدين - باب اللوق", "label": "Abdeen - Bab ElLouq"},
		}},
	}}})
	api.on("/merchant/locations", 200, map[string]any{"status": "success", "msg": "Get merchant pickup locations", "body": []any{
		map[string]any{"country": "EG", "_id": "671f5a8c167f3e3eaec00009", "name": "Second", "is_default": false, "contacts": []any{}},
		map[string]any{"country": "EG", "_id": "671f5a8c167f3e3eaec00001", "name": "Default Location", "city": "Cairo", "area": "Abdeen - Abdeen", "address_line": "Address", "landmark": "", "is_default": true,
			"contacts": []any{map[string]any{"name": "Contact Person Name", "phone": "0112XXXXXXX", "is_default": true}}},
	}})
}

func fincartRequest(locality string) ShipmentRequest {
	return ShipmentRequest{
		Reference: "ORD-1-1", ReceiverName: "Layla", ReceiverPhone: "+201000000000",
		AddressLine: "12 Nile St", City: "Cairo", Governorate: "cairo", Description: "2 × Vase", Pieces: 2,
		CashOnDelivery: EGP(47500), DeclaredValue: EGP(40000), Fragile: true, Insure: true,
		WaybillNote: "FRAGILE - GLASS", Locality: locality, WeightGrams: 1500,
	}
}

func TestFincartABookingNamesItsCityAndAreaTheDefaultPickupLocationAndTheCash(t *testing.T) {
	api := newFakeAPI(t)
	fakeFincartLookups(api)
	api.on("/v4/orders/create", 201, map[string]any{"statusCode": 201, "message": "Order Created Successfully", "data": map[string]any{
		"orderCode": "DMA-EX-00001234", "orderId": "6877b613a665f49134ef0001", "externalId": "JEG000336967001", "courier": "J&T",
		"orderStatus": "pending", "orderSubStatus": "new", "shortId": "Ab3C", "trackURL": "https://fincart.io/t/Ab3C", "courierLogo": "images/jt.png",
	}})

	booked, err := fincartProviderFor(t, api, nil).CreateShipment(context.Background(), fincartRequest("باب اللوق"))
	if err != nil {
		t.Fatal(err)
	}

	equal(t, booked.ExternalID, "6877b613a665f49134ef0001", "external id")
	equal(t, booked.TrackingNumber, "JEG000336967001", "courier's tracking number")
	sent := api.only("/v4/orders/create")
	body := sent.JSON(t)
	customer := body["customerDetails"].(map[string]any)
	address := customer["address"].(map[string]any)
	order := body["orderDetails"].(map[string]any)
	equal(t, sent.Header.Get("Authorization"), "fincart-token", "bare token")
	equal(t, body["instaShip"], any(true), "instaShip")
	equal(t, body["source"], any("s2s"), "source")
	equal(t, body["orderType"], any("delivery"), "orderType")
	_, hasCourier := body["courierID"]
	equal(t, hasCourier, false, "no courier id")
	equal(t, customer["phone"], any("01000000000"), "local phone")
	equal(t, address["city"], any("Cairo"), "city")
	equal(t, address["area"], any("Abdeen - Bab ElLouq"), "area")
	equal(t, order["paymentType"], any("with_cash_collection"), "payment type")
	equal(t, order["pickupLocationId"], any("671f5a8c167f3e3eaec00001"), "default location")
	equal(t, order["amount"], any(475.0), "amount")
	equal(t, order["noOfItems"], any(2.0), "items")
	equal(t, order["openPackageAllowed"], any(false), "open package")
	equal(t, order["referenceNumber"], any("ORD-1-1"), "reference")
	equal(t, order["serviceType"], any("standard"), "service type")
	equal(t, strings.HasPrefix(order["description"].(string), "FRAGILE"), true, "fragile note first")
}

func TestFincartABookingItHoldsWithoutACourierKeepsItsOrderCode(t *testing.T) {
	api := newFakeAPI(t)
	fakeFincartLookups(api)
	api.on("/v4/orders/create", 201, map[string]any{"statusCode": 201, "message": "Order marked as Missing Tracking. Review in Fincart Action Center.", "data": map[string]any{
		"orderCode": "DMA-DR-00005678", "orderId": "6877b613a665f49134ef0002", "orderStatus": "pending", "orderSubStatus": "missing tracking",
		"shortId": "Xy9Z", "trackURL": "https://fincart.io/t/Xy9Z", "courier": nil, "courierLogo": nil,
	}})

	booked, err := fincartProviderFor(t, api, nil).CreateShipment(context.Background(), fincartRequest("Abdeen"))
	if err != nil {
		t.Fatal(err)
	}

	equal(t, booked.TrackingNumber, "DMA-DR-00005678", "order code")
	address := api.only("/v4/orders/create").JSON(t)["customerDetails"].(map[string]any)["address"].(map[string]any)
	equal(t, address["area"], any("Abdeen - Abdeen"), "area")
}

func TestFincartAReturnPickupGoesToTheReturnLocationWithoutCash(t *testing.T) {
	api := newFakeAPI(t)
	fakeFincartLookups(api)
	api.on("/v4/orders/create", 201, map[string]any{"statusCode": 201, "data": map[string]any{"orderId": "6877b613a665f49134ef0003", "orderCode": "DMA-RT-1"}})

	if _, err := fincartProviderFor(t, api, nil).CreateReturnPickup(context.Background(), fincartRequest("Abdeen")); err != nil {
		t.Fatal(err)
	}

	body := api.only("/v4/orders/create").JSON(t)
	order := body["orderDetails"].(map[string]any)
	equal(t, body["orderType"], any("return"), "orderType")
	equal(t, order["paymentType"], any("without_cash_refund"), "payment type")
	equal(t, order["returnLocationId"], any("671f5a8c167f3e3eaec00001"), "return location")
	_, hasPickup := order["pickupLocationId"]
	equal(t, hasPickup, false, "no pickup location")
	equal(t, order["amount"], any(0.0), "no cash")
}

func TestFincartNoMatchingAreaRefusesTheBookingWithoutSendingIt(t *testing.T) {
	api := newFakeAPI(t)
	fakeFincartLookups(api)

	_, err := fincartProviderFor(t, api, nil).CreateShipment(context.Background(), fincartRequest("Unknown town"))

	ce := carrierErr(t, err)
	equal(t, ce.Transient, false, "transient")
	equal(t, ce.Code, CodeRefused, "code")
	equal(t, len(api.sent("/v4/orders/create")), 0, "nothing booked")
}

func TestFincartsErrorsReachTheAdmin(t *testing.T) {
	api := newFakeAPI(t)
	fakeFincartLookups(api)
	api.on("/v4/orders/create", 400, map[string]any{"statusCode": 400, "timestamp": "2025-07-16T14:35:59.275Z", "path": "/v4/orders/create", "message": "Bad Request Exception", "errors": []any{"Invalid Phone"}})

	_, err := fincartProviderFor(t, api, nil).CreateShipment(context.Background(), fincartRequest("Abdeen"))

	ce := carrierErr(t, err)
	equal(t, ce.Transient, false, "transient")
	equal(t, strings.Contains(ce.Message, "Invalid Phone"), true, "reason")
}

func TestFincartTheLabelIsThePDFItPrintsForTheOrder(t *testing.T) {
	api := newFakeAPI(t)
	api.on("/v4/orders/awb", 200, "%PDF-1.4 label", map[string]string{"Content-Type": "application/pdf"})

	label, err := fincartProviderFor(t, api, Settings{"label_type": "a6"}).Label(context.Background(), "JEG000336967001", "6877b613a665f49134ef0001")
	if err != nil {
		t.Fatal(err)
	}

	equal(t, string(label.Contents), "%PDF-1.4 label", "contents")
	equal(t, label.MimeType, "application/pdf", "mime type")
	filters := api.only("/v4/orders/awb").JSON(t)["filters"]
	want := map[string]any{"ids": []any{"6877b613a665f49134ef0001"}, "type": "a6"}
	if !reflect.DeepEqual(filters, want) {
		t.Errorf("filters: %v", filters)
	}
}

func TestFincartTrackingMapsStatusAndSubStatusWithTheFailedAttemptsReason(t *testing.T) {
	api := newFakeAPI(t)
	api.on("/v4/orders/external/6877b613a665f49134ef0001", 200, map[string]any{"statusCode": 200, "data": map[string]any{
		"id": "6877b613a665f49134ef0001", "orderNumber": "TAC-DR-00000001", "status": "processing", "subStatus": "failed attempt",
		"externalId": "JEG000336967001", "rejectionReason": "no answer",
	}})

	update, err := fincartProviderFor(t, api, nil).Track(context.Background(), "JEG000336967001", "6877b613a665f49134ef0001")
	if err != nil {
		t.Fatal(err)
	}

	equal(t, update.CarrierStatus, "processing:failed attempt", "code")
	equal(t, update.Status, StatusDeliveryFailed, "status")
	equal(t, update.Note, "no answer", "note")
}

func TestFincartCancellingPostsTheOrderIDAndARefusalIsNotRetried(t *testing.T) {
	api := newFakeAPI(t)
	api.on("/v4/orders/cancel", 200, map[string]any{"statusCode": 200, "message": "Bulk Orders cancelled successfully", "data": map[string]any{"status": "success", "msg": "Orders have been successfully canceled."}})
	api.on("/v4/orders/cancel", 403, map[string]any{"statusCode": 403, "message": "User is not authorized", "errors": []any{"User is not authorized"}})
	fincart := fincartProviderFor(t, api, nil)

	if err := fincart.Cancel(context.Background(), "JEG000336967001", "6877b613a665f49134ef0001"); err != nil {
		t.Fatal(err)
	}
	first := api.sent("/v4/orders/cancel")[0]
	equal(t, first.Method, http.MethodPost, "method")
	if filters := first.JSON(t)["filters"]; !reflect.DeepEqual(filters, map[string]any{"ids": []any{"6877b613a665f49134ef0001"}}) {
		t.Errorf("filters: %v", filters)
	}

	ce := carrierErr(t, fincart.Cancel(context.Background(), "JEG000336967002", "6877b613a665f49134ef0002"))
	equal(t, ce.Transient, false, "not retried")
	equal(t, strings.Contains(ce.Message, "User is not authorized"), true, "reason")
}

func TestFincartAWebhookIsAcceptedOnlyWithTheTokenAndReadsAsOneUpdate(t *testing.T) {
	body, _ := json.Marshal(map[string]any{
		"status": "processing", "subStatus": "out for delivery", "rejectionReason": nil, "supportNote": "Customer requested a delay",
		"trackingNumber": "ARX123456001", "returnTrackingNumber": nil, "statusUpdatedDate": 1738336796675,
		"orderId": "67387ce18aa2230090e00001", "orderNumber": "ZZZ-DR-0013001", "courier": "J&T", "courierLogo": "logo",
		"action": "Order Status Changed", "refNumber": "ORD-1-1",
	})
	push := func(token string) WebhookRequest {
		header := http.Header{"Content-Type": {"application/json"}}
		if token != "" {
			header.Set("Authorization", token)
		}
		return WebhookRequest{Method: http.MethodPost, Header: header, Body: body}
	}
	fincart := fincartProviderFor(t, nil, nil)

	equal(t, fincart.VerifyWebhook(push("hook-secret")), true, "right token")
	equal(t, fincart.VerifyWebhook(push("wrong")), false, "wrong token")
	equal(t, fincart.VerifyWebhook(push("")), false, "no token")

	updates := fincart.ParseWebhook(context.Background(), push("hook-secret"))
	if len(updates) != 1 {
		t.Fatalf("updates: %v", updates)
	}
	update := updates[0]
	equal(t, update.TrackingNumber, "ARX123456001", "tracking")
	equal(t, update.CarrierStatus, "processing:out for delivery", "code")
	equal(t, update.Status, StatusOutForDelivery, "status")
	equal(t, update.Note, "Customer requested a delay", "note")
	equal(t, update.EventKey, "67387ce18aa2230090e00001:processing:out for delivery:1738336796675", "event key")
	equal(t, update.OccurredAt.UnixMilli(), 1738336796675, "occurred at")
}
