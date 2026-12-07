package couriers

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// A courier described in configuration alone: templates in, dot paths out, its own status words
// and webhook. The configuration is the PHP package's shape, read from JSON.

const acmeJSON = `{
	"driver": "config",
	"mode": "production",
	"sandbox": {"base_url": "%SANDBOX%"},
	"production": {"base_url": "https://api.acme.test/api"},
	"auth": {"type": "header", "name": "X-Api-Key", "value": "acme-key"},
	"endpoints": {
		"create": {"method": "POST", "path": "orders", "body": {
			"ref": "{reference}", "name": "{receiverName}", "address": "{addressLine}, {city}",
			"cod": "{cashOnDelivery}", "pickup": {"phone": "{sender.phone}"}, "floor": "{floor}"
		}, "tracking_number": "data.awb", "external_id": "data.id"},
		"label": {"method": "GET", "path": "orders/{externalId}/label", "type": "url", "url": "data.url"},
		"track": {"method": "GET", "path": "track/{trackingNumber}", "status": "data.status", "note": "data.text", "occurred_at": "data.at"}
	},
	"statuses": {"DELIVERED": "delivered", "With Courier": "picked_up"},
	"webhook": {"secret": "hook-secret", "header": "X-Signature", "scheme": "hmac_sha256", "items": "events",
		"tracking_number": "awb", "status": "state", "event_id": "id"}
}`

func acmeClient(t *testing.T, sandbox string, rateCards map[CarrierID]RateCard) *Client {
	t.Helper()
	var acme CarrierConfig
	if err := json.Unmarshal([]byte(strings.ReplaceAll(acmeJSON, "%SANDBOX%", sandbox)), &acme); err != nil {
		t.Fatal(err)
	}
	return New(Config{
		Carriers:  map[CarrierID]CarrierConfig{"acme": acme},
		Sender:    Sender{Phone: "01099999999"},
		RateCards: rateCards,
	})
}

func acmeRequest() ShipmentRequest {
	return ShipmentRequest{Reference: "ORD-1", ReceiverName: "Layla", ReceiverPhone: "01000000000", AddressLine: "12 Nile St", City: "Cairo", Governorate: "cairo", Description: "Vase", Pieces: 1, CashOnDelivery: EGP(47500), DeclaredValue: EGP(40000)}
}

func TestConfigOnlyCarrierIsBuiltFromConfigAndCallsItsSandboxOutsideProduction(t *testing.T) {
	client := acmeClient(t, "https://sandbox.acme.test/api", nil)

	p := mustCarrier(t, client, "acme")
	_, isConfigurable := p.(*configurableProvider)
	equal(t, isConfigurable, true, "config-only adapter")
	equal(t, client.Supports("acme"), true, "supported")
	equal(t, client.Environment("acme"), Sandbox, "sandbox outside production")
	found := false
	for _, n := range client.Names() {
		found = found || n == "acme"
	}
	equal(t, found, true, "listed")
}

func TestConfigOnlyABookingFillsTheTemplatesAndReadsTheAnswer(t *testing.T) {
	api := newFakeAPI(t)
	api.on("/api/orders", 200, map[string]any{"data": map[string]any{"awb": "AC123", "id": 77}})

	booked, err := mustCarrier(t, acmeClient(t, api.URL("/api"), nil), "acme").CreateShipment(context.Background(), acmeRequest())
	if err != nil {
		t.Fatal(err)
	}

	equal(t, booked.TrackingNumber, "AC123", "tracking")
	equal(t, booked.ExternalID, "77", "external id")
	sent := api.only("/api/orders")
	body := sent.JSON(t)
	equal(t, sent.Header.Get("X-Api-Key"), "acme-key", "auth header")
	equal(t, body["ref"], any("ORD-1"), "ref")
	equal(t, body["address"], any("12 Nile St, Cairo"), "address")
	equal(t, body["cod"], any(475.0), "cod in major units, a number")
	if !reflect.DeepEqual(body["pickup"], map[string]any{"phone": "01099999999"}) {
		t.Errorf("pickup: %v", body["pickup"])
	}
	_, hasFloor := body["floor"]
	equal(t, hasFloor, false, "an empty value drops its key")
}

func TestConfigOnlyTrackingMapsItsWordsCaseInsensitivelyAndLearnsUnknownOnes(t *testing.T) {
	api := newFakeAPI(t)
	api.on("/api/track/AC1", 200, map[string]any{"data": map[string]any{"status": "with courier", "at": "2026-12-07T10:00:00Z"}})
	api.on("/api/track/AC2", 200, map[string]any{"data": map[string]any{"status": "RTO_IN_PROGRESS", "text": "Returning to shipper"}})
	client := acmeClient(t, api.URL("/api"), nil)
	acme := mustCarrier(t, client, "acme")
	ctx := context.Background()

	known, err := acme.Track(ctx, "AC1", "")
	if err != nil {
		t.Fatal(err)
	}
	unknown, err := acme.Track(ctx, "AC2", "")
	if err != nil {
		t.Fatal(err)
	}

	equal(t, known.Status, StatusPickedUp, "known word")
	equal(t, known.OccurredAt.Format("2006-01-02"), "2026-12-07", "occurred at")
	equal(t, unknown.Status, StatusUnknown, "unknown word")
	equal(t, client.Statuses().Unknown(ctx, "acme")[0].Suggestion, StatusReturning, "suggestion")
}

func TestConfigOnlyALabelLinkAndAMissingOperation(t *testing.T) {
	api := newFakeAPI(t)
	api.on("/api/orders/77/label", 200, map[string]any{"data": map[string]any{"url": "https://acme.test/l/77.pdf"}})
	acme := mustCarrier(t, acmeClient(t, api.URL("/api"), nil), "acme")

	label, err := acme.Label(context.Background(), "AC123", "77")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, label.URL, "https://acme.test/l/77.pdf", "label url")

	ce := carrierErr(t, acme.Cancel(context.Background(), "AC123", "77"))
	equal(t, ce.Code, CodeNotImplemented, "code")
	equal(t, ce.Message, "acme: cancel is not implemented (see the adapter's TODO)", "message")
}

func TestConfigOnlyARefusalCarriesTheCouriersMessage(t *testing.T) {
	api := newFakeAPI(t)
	api.on("/api/orders", 422, map[string]any{"message": "Invalid phone"})

	_, err := mustCarrier(t, acmeClient(t, api.URL("/api"), nil), "acme").CreateShipment(context.Background(), acmeRequest())

	equal(t, carrierErr(t, err).Message, "acme create: Invalid phone", "message")
}

func TestConfigOnlyItsSignedWebhookReachesTheAppAndABadSignatureIsRefused(t *testing.T) {
	client := acmeClient(t, "https://sandbox.acme.test/api", nil)
	var mu sync.Mutex
	var events []WebhookEvent
	mux := http.NewServeMux()
	mux.Handle("POST /webhooks/couriers/{carrier}", client.WebhookHandler(func(_ context.Context, e WebhookEvent) error {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, e)
		return nil
	}))
	body := `{"events":[{"id":"e1","awb":"AC123","state":"DELIVERED"},{"id":"e2","awb":"AC124","state":"With Courier"}]}`
	send := func(signature string) int {
		req := httptest.NewRequest(http.MethodPost, "/webhooks/couriers/acme", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Signature", signature)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code
	}
	mac := hmac.New(sha256.New, []byte("hook-secret"))
	mac.Write([]byte(body))

	equal(t, send(hex.EncodeToString(mac.Sum(nil))), http.StatusOK, "signed")
	equal(t, send("forged"), http.StatusUnauthorized, "forged")

	equal(t, len(events), 2, "one event per update")
	equal(t, events[0].Update.EventKey, "e1", "event id")
	equal(t, events[0].Update.Status, StatusDelivered, "status")
	equal(t, events[1].Update.Status, StatusPickedUp, "case-insensitive word")
}

func TestConfigOnlyCarrierFromTypedGoValues(t *testing.T) {
	api := newFakeAPI(t)
	api.on("/api/track/AC1", 200, map[string]any{"data": map[string]any{"status": "DELIVERED"}})
	client := New(Config{Carriers: map[CarrierID]CarrierConfig{"acme": {
		Driver:  "config",
		Sandbox: Settings{"base_url": api.URL("/api")},
		Shared: Settings{
			"auth":      ConfigAuth{Type: "bearer", Token: "t0k"},
			"endpoints": map[string]ConfigEndpoint{"track": {Path: "track/{trackingNumber}", Status: "data.status"}},
			"statuses":  map[string]string{"DELIVERED": "delivered"},
		},
	}}})

	update, err := mustCarrier(t, client, "acme").Track(context.Background(), "AC1", "")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, update.Status, StatusDelivered, "status")
	equal(t, api.only("/api/track/AC1").Header.Get("Authorization"), "Bearer t0k", "bearer token")
}

func TestAZoneRateCardPricesAnyCarrier(t *testing.T) {
	var card RateCard
	_ = json.Unmarshal([]byte(`{
		"type": "zone",
		"rates": {"1": 60, "2": 80},
		"fees": {"free_kg": 1, "extra_kg_fee": 5, "cod_fixed": 5, "cod_free_up_to": 1000, "cod_percent": 1, "vat_percent": 14},
		"zones": {"cairo": "1", "damietta": "2", "north_sinai": ""},
		"city_zones": [{"zone": "2", "names": ["Obour", "العبور"]}]
	}`), &card)
	acme := mustCarrier(t, acmeClient(t, "https://sandbox.acme.test/api", map[CarrierID]RateCard{"acme": card}), "acme")
	quote := func(g Governorate, towns ...string) Quote {
		quotes, err := acme.Quote(context.Background(), Parcel{Governorate: g, Localities: towns, WeightGrams: 2500, WeightKnown: true, Size: SizeMedium, SizeKnown: true, DeclaredValue: EGP(0), CashOnDelivery: EGP(150000)})
		if err != nil {
			t.Fatal(err)
		}
		return quotes[0]
	}

	// zone 1: 60; 2.5 kg = 3 kg, 2 above the free one: 10; COD 5 + 1% of the 500 above 1,000 = 10; VAT 14% of 80
	assertLines(t, quote(Cairo).Lines, lines("shipping", 6000, "weight", 1000, "cod", 1000, "vat", 1120))
	equal(t, quote(Qalyubia, "العبور").Zone, "2", "town zone")
	equal(t, quote(NorthSinai).Reason, "not_served", "not served")
}
