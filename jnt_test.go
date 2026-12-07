package couriers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"
)

// J&T's sandbox counts a call toward joint debugging only with the account's `?uuid=` from its
// Sandbox Mgt page; calls carry it when the uuid setting is set and stay plain without it.

const jntPath = "/webopenplatformapi/api"

func jntClient(api *fakeAPI, extra Settings) *Client {
	sandbox := Settings{"base_url": api.URL(jntPath), "api_account": "acct", "private_key": "key"}
	for k, v := range extra {
		sandbox[k] = v
	}
	return New(Config{Carriers: map[CarrierID]CarrierConfig{Jnt: {Sandbox: sandbox}}})
}

func jntTrace(api *fakeAPI) {
	api.on(jntPath+"/logistics/trace", 200, map[string]any{"code": "1", "msg": "success", "data": []any{map[string]any{"billCode": "JT1", "details": []any{}}}})
}

func TestJntSandboxCallsCarryTheAccountsUUIDForJointDebugging(t *testing.T) {
	api := newFakeAPI(t)
	jntTrace(api)

	_, err := mustCarrier(t, jntClient(api, Settings{"uuid": "d926331eec8441d89849018d7d0f2a4a"}), Jnt).Track(context.Background(), "JT1", "")
	if err != nil {
		t.Fatal(err)
	}

	sent := api.only("/logistics/trace")
	equal(t, sent.RawQuery, "uuid=d926331eec8441d89849018d7d0f2a4a", "query")
	equal(t, sent.Header.Get("apiAccount"), "acct", "apiAccount header")
	biz := sent.Form(t).Get("bizContent")
	equal(t, biz, `{"billCodes":"JT1"}`, "bizContent")
	equal(t, sent.Header.Get("digest"), jntSign(biz+"key"), "digest header")
}

func TestJntWithoutAUUIDTheAddressStaysPlain(t *testing.T) {
	api := newFakeAPI(t)
	jntTrace(api)

	update, err := mustCarrier(t, jntClient(api, nil), Jnt).Track(context.Background(), "JT1", "")
	if err != nil {
		t.Fatal(err)
	}

	equal(t, api.only("/logistics/trace").RawQuery, "", "query")
	equal(t, update.Status, StatusCreated, "no scans yet")
}

// J&T's sandbox refuses an order without payType ("Pay type error") and a print without printSize.
func TestJntAnOrderCarriesThePayTypeAndAPrintTheLabelSize(t *testing.T) {
	api := newFakeAPI(t)
	api.on(jntPath+"/order/addOrder", 200, map[string]any{"code": "1", "msg": "success", "data": map[string]any{"billCode": "UEG1"}})
	api.on(jntPath+"/order/printOrder", 200, map[string]any{"code": "1", "msg": "success", "data": map[string]any{"billCode": "UEG1", "base64EncodeContent": base64.StdEncoding.EncodeToString([]byte("%PDF-1.4"))}})
	jnt := mustCarrier(t, jntClient(api, Settings{"customer_code": "J0086024138", "customer_password": "pw", "default_weight": "1"}), Jnt)
	ctx := context.Background()

	booked, err := jnt.CreateShipment(ctx, ShipmentRequest{
		Reference: "ORD-1", ReceiverName: "Mona", ReceiverPhone: "01011112222", AddressLine: "10 Abbas El Akkad",
		Area: "Nasr City", City: "Cairo", Governorate: "Cairo", Description: "Vase", Pieces: 1,
		CashOnDelivery: EGP(10000), DeclaredValue: EGP(10000), Fragile: true, WaybillNote: "FRAGILE",
	})
	if err != nil {
		t.Fatal(err)
	}
	label, err := jnt.Label(ctx, booked.TrackingNumber, booked.ExternalID)
	if err != nil {
		t.Fatal(err)
	}

	equal(t, booked.TrackingNumber, "UEG1", "tracking")
	equal(t, booked.ExternalID, "ORD-1", "external id is the txlogisticId")
	equal(t, string(label.Contents), "%PDF-1.4", "label")
	var order, print map[string]any
	_ = json.Unmarshal([]byte(api.only("/order/addOrder").Form(t).Get("bizContent")), &order)
	_ = json.Unmarshal([]byte(api.only("/order/printOrder").Form(t).Get("bizContent")), &print)
	equal(t, order["payType"], any("PP_PM"), "payType")
	equal(t, order["goodsType"], any("ITN7"), "fragile goods")
	equal(t, order["weight"], any(1.0), "default weight")
	equal(t, print["printSize"], any("1"), "printSize")
}

func TestJntWebhookIsVerifiedByItsDigestAndEachScanIsAnUpdate(t *testing.T) {
	client := New(Config{Carriers: map[CarrierID]CarrierConfig{Jnt: {Sandbox: Settings{"private_key": "key"}}}})
	jnt := mustCarrier(t, client, Jnt)
	content := `{"billCode":"JT9","details":[{"scanTypeCode":"10","scanTime":"2026-12-07 12:00:00"},{"scanTypeCode":"8","scanTime":"2026-12-07 09:00:00"}]}`
	push := func(digest string) WebhookRequest {
		return WebhookRequest{Method: "POST", Header: map[string][]string{"Content-Type": {"application/x-www-form-urlencoded"}, "Digest": {digest}}, Body: []byte("bizContent=" + urlEncode(content))}
	}

	equal(t, jnt.VerifyWebhook(push(jntSign(content+"key"))), true, "signed")
	equal(t, jnt.VerifyWebhook(push("forged")), false, "forged")

	updates := jnt.ParseWebhook(context.Background(), push(jntSign(content+"key")))
	if len(updates) != 2 {
		t.Fatalf("updates: %v", updates)
	}
	equal(t, updates[0].Status, StatusOutForDelivery, "oldest scan first")
	equal(t, updates[1].Status, StatusDelivered, "then delivered")
	equal(t, updates[1].EventKey, "JT9:10:2026-12-07 12:00:00", "event key")
	equal(t, jnt.WebhookAcknowledgement()["data"], any("SUCCESS"), "acknowledgement")
}
