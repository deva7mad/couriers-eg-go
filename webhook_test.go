package couriers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The webhook handler: the carrier's secret checked first, then one event per update.

func bostaWebhookClient() *Client {
	return New(Config{Carriers: map[CarrierID]CarrierConfig{Bosta: {Shared: Settings{"webhook_secret": "bosta-secret"}}}})
}

func postWebhook(t *testing.T, handler http.Handler, path, body, authorization string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestAVerifiedPushFiresAnEventWithTheMappedStatus(t *testing.T) {
	var events []WebhookEvent
	handler := bostaWebhookClient().WebhookHandler(func(_ context.Context, e WebhookEvent) error {
		events = append(events, e)
		return nil
	})

	rec := postWebhook(t, handler, "/webhooks/couriers/bosta", `{"_id":"d1","trackingNumber":"7234","state":45,"timeStamp":1765000000000,"receiver":{"phone":"01000000000"}}`, "bosta-secret")

	equal(t, rec.Code, http.StatusOK, "status")
	equal(t, rec.Body.String(), "{}", "empty acknowledgement")
	if len(events) != 1 {
		t.Fatalf("events: %v", events)
	}
	e := events[0]
	equal(t, e.Carrier, Bosta, "carrier")
	equal(t, e.Update.TrackingNumber, "7234", "tracking")
	equal(t, e.Update.Status, StatusDelivered, "status")
	equal(t, e.Update.EventKey, "d1:45:1765000000000", "event key")
	equal(t, e.Update.OccurredAt.UnixMilli(), 1765000000000, "occurred at")
	equal(t, e.Payload.(map[string]any)["receiver"], any(RedactedMask), "payload is scrubbed")
}

func TestAWrongSecretIsRefusedBeforeAnythingIsParsed(t *testing.T) {
	called := false
	handler := bostaWebhookClient().WebhookHandler(func(context.Context, WebhookEvent) error {
		called = true
		return nil
	})

	rec := postWebhook(t, handler, "/webhooks/couriers/bosta", `{"trackingNumber":"7234","state":45}`, "guess")

	equal(t, rec.Code, http.StatusUnauthorized, "status")
	equal(t, called, false, "nothing parsed")
}

func TestAnUnknownCarrierIsNotFound(t *testing.T) {
	rec := postWebhook(t, bostaWebhookClient().WebhookHandler(nil), "/webhooks/couriers/nope", `{}`, "")

	equal(t, rec.Code, http.StatusNotFound, "status")
}

func TestJntGetsTheAcknowledgementItsPushProtocolExpects(t *testing.T) {
	client := New(Config{Carriers: map[CarrierID]CarrierConfig{Jnt: {Shared: Settings{"private_key": "key"}}}})
	content := `{"billCode":"JT9","details":[{"scanTypeCode":"10","scanTime":"2026-12-07 12:00:00"}]}`
	request := WebhookRequest{
		Method: http.MethodPost,
		Header: http.Header{"Content-Type": {"application/x-www-form-urlencoded"}, "Digest": {jntSign(content + "key")}},
		Body:   []byte("bizContent=" + urlEncode(content)),
	}

	status, body := client.HandleWebhook(context.Background(), Jnt, request, nil)

	equal(t, status, http.StatusOK, "status")
	equal(t, string(body), `{"code":"1","data":"SUCCESS","msg":"success"}`, "acknowledgement")
}

func TestAFailingListenerAsksTheCarrierToPushAgain(t *testing.T) {
	handler := bostaWebhookClient().WebhookHandler(func(context.Context, WebhookEvent) error { return errors.New("database down") })

	rec := postWebhook(t, handler, "/webhooks/couriers/bosta", `{"trackingNumber":"7234","state":45}`, "bosta-secret")

	equal(t, rec.Code, http.StatusInternalServerError, "status")
}
