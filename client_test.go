package couriers

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// Building adapters: the sandbox outside production, by-hand carriers, carriers you register, and
// every call logged (scrubbed, tied to your reference) with outages told apart from refusals.

func TestOutsideProductionACarrierInProductionModeStillCallsItsSandbox(t *testing.T) {
	client := New(Config{Carriers: map[CarrierID]CarrierConfig{Bosta: {Mode: Production}}})

	equal(t, client.Environment(Bosta), Sandbox, "environment")
}

func TestInProductionTheModeDecides(t *testing.T) {
	client := New(Config{Production: true, Carriers: map[CarrierID]CarrierConfig{Bosta: {Mode: Production}, Jnt: {Mode: Sandbox}}})

	equal(t, client.Environment(Bosta), Production, "bosta")
	equal(t, client.Environment(Jnt), Sandbox, "jnt")
	equal(t, New(Config{AllowLiveOutsideProduction: true, Carriers: map[CarrierID]CarrierConfig{Bosta: {Mode: Production}}}).Environment(Bosta), Production, "allowed outside production")
}

func TestTheAdapterReadsTheKeysOfTheEnvironmentInUse(t *testing.T) {
	var sent *http.Request
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		sent = r
		return jsonResponse(200, `{"data":{"state":{"code":24}}}`), nil
	})
	client := New(Config{
		HTTPClient: &http.Client{Transport: transport},
		Carriers: map[CarrierID]CarrierConfig{Bosta: {
			Mode:       Production,
			Sandbox:    Settings{"api_key": "sandbox-key"},
			Production: Settings{"api_key": "live-key"},
		}},
	})

	update, err := mustCarrier(t, client, Bosta).Track(context.Background(), "T1", "")
	if err != nil {
		t.Fatal(err)
	}

	equal(t, sent.Header.Get("Authorization"), "sandbox-key", "key")
	equal(t, strings.HasPrefix(sent.URL.String(), "https://stg-app.bosta.co/api/v2/deliveries/business/T1"), true, "Bosta's staging host by default")
	equal(t, update.Status, StatusInTransit, "status")
}

func TestACarrierBookedByHandGetsTheManualAdapterWhichRefusesAPICalls(t *testing.T) {
	client := New(Config{
		Carriers:  map[CarrierID]CarrierConfig{Jnt: {ByHand: true}},
		RateCards: map[CarrierID]RateCard{Jnt: loadRateCards(t)["jnt"]},
	})
	jnt := mustCarrier(t, client, Jnt)

	equal(t, IsManual(jnt), true, "manual adapter")
	_, err := jnt.Track(context.Background(), "T1", "")
	ce := carrierErr(t, err)
	equal(t, ce.Code, CodeByHand, "code")
	equal(t, ce.Transient, false, "transient")
	equal(t, ce.Message, "jnt: track is done by hand (no API access)", "message")

	quotes, err := jnt.Quote(context.Background(), testParcel(Cairo))
	if err != nil || !quotes[0].Available {
		t.Fatalf("a by-hand carrier still quotes from its rate card: %v %v", quotes, err)
	}
}

func TestACourierWithoutAnAdapterCanBeBookedByHandAndStillQuote(t *testing.T) {
	client := New(Config{
		Carriers:  map[CarrierID]CarrierConfig{"turbo": {ByHand: true}},
		RateCards: map[CarrierID]RateCard{"turbo": {Type: "zone", Rates: map[string]any{"1": 55}, Zones: map[Governorate]string{Cairo: "1"}}},
	})
	turbo := mustCarrier(t, client, "turbo")

	quotes, err := turbo.Quote(context.Background(), testParcel(Cairo, uninsured()))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, total(t, quotes[0]), 5500, "quoted from its rate card")
	_, err = turbo.CreateShipment(context.Background(), routerRequest())
	equal(t, carrierErr(t, err).Code, CodeByHand, "booked by hand")
	equal(t, client.Supports("turbo"), true, "supported")
}

func TestBuiltInCarriersGetTheirOwnAdapter(t *testing.T) {
	client := New(Config{})

	_, isBosta := mustCarrier(t, client, Bosta).(*bostaProvider)
	_, isJnt := mustCarrier(t, client, Jnt).(*jntProvider)
	_, schedulesPickups := mustCarrier(t, client, Bosta).(PickupScheduler)
	equal(t, isBosta, true, "bosta")
	equal(t, isJnt, true, "jnt")
	equal(t, schedulesPickups, true, "bosta schedules pickups")
}

func TestARegisteredCarrierIsBuiltWithItsSettings(t *testing.T) {
	client := New(Config{Carriers: map[CarrierID]CarrierConfig{"acme": {Shared: Settings{"api_key": "acme-key"}}}})
	var received []string
	client.Extend("acme", func(deps CarrierDeps) (Provider, error) {
		received = []string{deps.Settings.String("api_key"), string(deps.Name)}
		return &manualProvider{NewBaseProvider(deps)}, nil
	})

	mustCarrier(t, client, "acme")

	equal(t, strings.Join(received, ","), "acme-key,acme", "factory input")
	equal(t, client.Supports("acme"), true, "supported")
	equal(t, client.Names()[len(client.Names())-1], "acme", "listed")
}

func TestAnUnknownCarrierIsRefused(t *testing.T) {
	_, err := New(Config{}).Carrier("nope")

	equal(t, errors.Is(err, ErrUnknownCarrier), true, "unknown carrier")
}

func TestEveryCallIsLoggedScrubbedAndTiedToTheReference(t *testing.T) {
	calls := &callRecorder{}
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResponse(200, `{"data":{"state":{"code":45}},"receiver":{"phone":"01000000000"}}`), nil
	})
	client := New(Config{
		HTTPClient: &http.Client{Transport: transport}, Logger: calls,
		Carriers: map[CarrierID]CarrierConfig{Bosta: {Sandbox: Settings{"api_key": "secret-key"}}},
	})
	bosta := mustCarrier(t, client, Bosta)

	_, _ = bosta.Track(WithReference(context.Background(), 42), "T1", "")
	_, _ = bosta.Track(context.Background(), "T2", "")

	if len(calls.calls) != 2 {
		t.Fatalf("calls: %d", len(calls.calls))
	}
	first, second := calls.calls[0], calls.calls[1]
	equal(t, first.Carrier, Bosta, "carrier")
	equal(t, first.Operation, "track", "operation")
	equal(t, first.Method, "GET", "method")
	equal(t, first.StatusCode, 200, "status")
	equal(t, first.Reference, any(42), "reference")
	equal(t, first.Response.(map[string]any)["receiver"], any(RedactedMask), "scrubbed")
	equal(t, second.Reference, nil, "no reference")
}

func TestACarrierAnswering5xxIsATransientFailureAndA4xxIsNot(t *testing.T) {
	calls := &callRecorder{}
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/T1") {
			return jsonResponse(503, "down"), nil
		}
		return jsonResponse(404, `{"message":"Delivery not found"}`), nil
	})
	client := New(Config{
		HTTPClient: &http.Client{Transport: transport}, Logger: calls,
		Carriers: map[CarrierID]CarrierConfig{Bosta: {Sandbox: Settings{"api_key": "k"}}},
	})
	bosta := mustCarrier(t, client, Bosta)

	_, outageErr := bosta.Track(context.Background(), "T1", "")
	_, refusalErr := bosta.Track(context.Background(), "T2", "")
	outage, refusal := carrierErr(t, outageErr), carrierErr(t, refusalErr)

	equal(t, outage.Transient, true, "outage transient")
	equal(t, outage.Code, CodeUnavailable, "outage code")
	equal(t, refusal.Transient, false, "refusal transient")
	equal(t, refusal.Code, CodeRefused, "refusal code")
	equal(t, refusal.Message, "bosta track: Delivery not found", "refusal message")
	equal(t, calls.calls[0].Failed(), true, "logged as failed")
}

func TestAConnectionErrorIsTransient(t *testing.T) {
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("connection refused") })
	client := New(Config{HTTPClient: &http.Client{Transport: transport}, Carriers: map[CarrierID]CarrierConfig{Bosta: {Sandbox: Settings{"api_key": "k"}}}})

	_, err := mustCarrier(t, client, Bosta).Track(context.Background(), "T1", "")

	equal(t, carrierErr(t, err).Transient, true, "transient")
}

func TestASOAPClientFaultIsARefusalNotAnOutage(t *testing.T) {
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResponse(500, `<soap:Envelope><soap:Body><soap:Fault><faultcode>soap:Client</faultcode><faultstring>Invalid ClientID</faultstring></soap:Fault></soap:Body></soap:Envelope>`), nil
	})
	carrierHTTP := NewCarrierHTTP(&http.Client{Transport: transport}, nil, 0)

	_, err := carrierHTTP.Send(context.Background(), "naqel", Request{Operation: "create", Method: "POST", URL: "https://naqel.test/x.asmx"})

	ce := carrierErr(t, err)
	equal(t, ce.Transient, false, "transient")
	equal(t, ce.Message, "naqel create: Invalid ClientID", "message")
}

func TestAMissingKeyIsNotConfigured(t *testing.T) {
	_, err := mustCarrier(t, New(Config{}), Bosta).Track(context.Background(), "T1", "")

	ce := carrierErr(t, err)
	equal(t, ce.Code, CodeNotConfigured, "code")
	equal(t, ce.Message, "bosta: credentials are not configured for this environment", "message")
}

func TestAFailureReadsInEitherLanguage(t *testing.T) {
	equal(t, NewRefused("x").Label(Arabic), "رفضت شركة الشحن الحجز.", "arabic error")
	equal(t, Bosta.Label(Arabic), "بوسطة", "arabic carrier")
	equal(t, SideUp.LabelWith("pdc", English), "SideUp · PDC", "with courier")
	equal(t, Qalyubia.Label(Arabic), "القليوبية", "governorate")
	g, ok := GovernorateFromCity("القاهرة")
	equal(t, ok && g == Cairo, true, "governorate from an Arabic city")
}

func TestTheRedactorScrubsSecretsAndPersonalDetailsButKeepsReferences(t *testing.T) {
	scrubbed := Scrub(map[string]any{
		"apiKey": "k", "receiver_phone": "010", "businessReference": "ORD-1", "trackingNumber": "T1",
		"items": []any{map[string]any{"itemName": "Vase", "customer": "Layla"}}, "label": strings.Repeat("x", 1001),
	}).(map[string]any)

	equal(t, scrubbed["apiKey"], any(RedactedMask), "secret")
	equal(t, scrubbed["receiver_phone"], any(RedactedMask), "personal")
	equal(t, scrubbed["businessReference"], any("ORD-1"), "reference kept")
	equal(t, scrubbed["trackingNumber"], any("T1"), "tracking kept")
	item := scrubbed["items"].([]any)[0].(map[string]any)
	equal(t, item["itemName"], any("Vase"), "item name kept")
	equal(t, item["customer"], any(RedactedMask), "nested personal")
	equal(t, scrubbed["label"], any("[1001 bytes omitted]"), "long string cut")
}

func TestMoneyIsIntegerMinorUnits(t *testing.T) {
	equal(t, EGP(10716).Format(English), "EGP 107.16", "format")
	equal(t, EGP(349900).Format(English), "EGP 3,499", "whole amount")
	equal(t, EGP(10716).Format(Arabic), "١٠٧٫١٦ ج.م.", "arabic")
	m, err := ParseMoney("149.5", "")
	equal(t, err == nil && m.Minor == 14950, true, "parse")
	m, _ = ParseMoney("0.29", "")
	equal(t, m.Minor, 29, "no float drift")
	_, err = NewMoney(-1, "")
	equal(t, err != nil, true, "negative refused")
	equal(t, EGP(47500).Decimal(), "475.00", "decimal")
}
