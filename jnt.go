package couriers

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	jntPasswordSalt = "jadada236t2"
	jntFragileGoods = "ITN7" // goodsType / itemType ITN7 = "Fragile Items"
	jntNormalGoods  = "ITN6"
)

// `scanType` as numbered in the trace docs (logistics/query).
var jntStatusMap = map[string]TrackingStatus{
	"1":  StatusPickedUp,       // express mail collection
	"2":  StatusInTransit,      // warehouse scanning (disabled)
	"3":  StatusInTransit,      // mail scanning
	"4":  StatusInTransit,      // arrival scanning
	"5":  StatusInTransit,      // out of warehouse
	"6":  StatusInTransit,      // inbound
	"7":  StatusUnknown,        // proxy revenue scan
	"8":  StatusOutForDelivery, // express take-out (delivery scan)
	"9":  StatusInTransit,      // outbound
	"10": StatusDelivered,      // signing for express mail
	"11": StatusDeliveryFailed, // problem scan
	"12": StatusOnHold,         // warehousing of stored parts
	"13": StatusReturned,       // return signature
	"14": StatusReturning,      // return scan
	"15": StatusInTransit,      // forward scan
}

// jntProvider is J&T Express Egypt, from its open platform docs (https://open.jtjms-eg.com):
// basic (signing), order/addOrder, order/printOrder, order/cancelOrder, logistics/trace, and the
// track push.
//
// Every call is a form post with one field, `bizContent` (a JSON string), and the headers
// `apiAccount`, `timestamp` (ms) and `digest` = base64(md5(bizContent + privateKey)). Order calls
// also carry a business `digest` = base64(md5(customerCode + UPPER(md5(password + "jadada236t2"))
// + privateKey)).
//
// Fragile: J&T has no fragile flag, but its goods types include ITN7 "Fragile Items"; insurance
// is `offerFee` (insured amount, EGP); the declared value goes on the item (`items[].itemValue`).
//
// TODO(jnt): the trace sample sends `scanType` as text ("Delivery scan") while the field table
// lists numbers 1–15; StatusMap maps the documented numbers only — confirm what `scanTypeCode` carries.
// TODO(jnt): webhook verification recomputes the header digest the way requests are signed; the
// push docs list the same headers but don't state the check. Confirm with J&T, and how the push URL
// is registered.
// TODO(jnt): receiver prov/city/area must match J&T's address list (errors 145003060–62); the
// adapter sends the governorate's English name and the receiver's city/area — map them via the PCA
// lookup if refused.
//
// `weight` (kg) is the parcel's (ShipmentRequest.WeightGrams); the default_weight setting stands
// in when there is none. Without J&T API access, set ByHand: quotes still work.
type jntProvider struct{ BaseProvider }

func (j *jntProvider) StatusMap() map[string]TrackingStatus { return jntStatusMap }

func (j *jntProvider) CreateShipment(ctx context.Context, request ShipmentRequest) (BookedShipment, error) {
	business, err := j.business()
	if err != nil {
		return BookedShipment{}, err
	}
	weight := 0.0
	if request.WeightGrams > 0 {
		weight = roundTo(float64(request.WeightGrams)/1000, 2)
	} else {
		fallback, err := j.Setting("default_weight")
		if err != nil {
			return BookedShipment{}, err
		}
		weight, _ = strconv.ParseFloat(fallback, 64)
	}
	goods := jntNormalGoods
	if request.Fragile {
		goods = jntFragileGoods
	}
	area := firstNonEmpty(request.Area, request.City)
	receiver := map[string]any{
		"name":        request.ReceiverName,
		"mobile":      request.ReceiverPhone,
		"phone":       firstNonEmpty(request.ReceiverSecondPhone, request.ReceiverPhone),
		"countryCode": "EGY",
		"prov":        request.City,
		"city":        area,
		"area":        area,
		"street":      request.AddressLine,
		"building":    request.Building,
		"floor":       request.Floor,
		"flats":       request.Apartment,
	}
	if request.Longitude != nil {
		receiver["longitude"] = *request.Longitude
	}
	if request.Latitude != nil {
		receiver["latitude"] = *request.Latitude
	}
	sender := map[string]any{}
	j.Settings.Decode("sender", &sender)
	senderBody := map[string]any{
		"name": sender["name"], "mobile": sender["phone"], "phone": sender["phone"], "countryCode": "EGY",
		"prov": sender["governorate"], "city": sender["city"], "area": sender["area"], "street": sender["address"],
	}
	for k, v := range senderBody {
		if !truthy(v) {
			delete(senderBody, k)
		}
	}
	var offerFee any
	if request.Insure {
		offerFee = request.DeclaredValue.major()
	}
	biz := map[string]any{
		"customerCode": business["customerCode"],
		"digest":       business["digest"],
		"txlogisticId": request.Reference,
		// required ("Pay type error" without it). PP_PM: the merchant settles freight monthly with J&T
		"payType":       firstNonEmpty(j.Optional("pay_type"), "PP_PM"),
		"expressType":   "EZ",
		"deliveryType":  "04",
		"operateType":   1,
		"goodsType":     goods,
		"weight":        weight,
		"totalQuantity": 1,
		"itemsValue":    request.CashOnDelivery.major(),
		"priceCurrency": "EGP",
		"offerFee":      offerFee,
		"remark":        cut(request.WaybillNote, 200),
		"sender":        senderBody,
		"receiver":      compactEmpty(receiver),
		"items": []any{map[string]any{
			"itemType":      goods,
			"itemName":      cut(request.Description, 100),
			"number":        1,
			"itemValue":     request.DeclaredValue.major(),
			"priceCurrency": "EGP",
			"desc":          cut(request.WaybillNote, 200),
		}},
	}
	resp, err := j.call(ctx, "create", "order/addOrder", biz)
	if err != nil {
		return BookedShipment{}, err
	}
	billCode := resp.String("data.billCode")
	if billCode == "" {
		return BookedShipment{}, j.Refused(resp, "create", "")
	}
	// txlogisticId is what cancelOrder takes: kept as the external id
	return BookedShipment{ExternalID: request.Reference, TrackingNumber: billCode}, nil
}

func (j *jntProvider) Label(ctx context.Context, trackingNumber, _ string) (ShippingLabel, error) {
	business, err := j.business()
	if err != nil {
		return ShippingLabel{}, err
	}
	// printSize is required ("printSize not null"); 1 = the 100×150 mm label
	business["billCode"] = trackingNumber
	business["printSize"] = "1"
	resp, err := j.call(ctx, "label", "order/printOrder", business)
	if err != nil {
		return ShippingLabel{}, err
	}
	pdf, decodeErr := base64.StdEncoding.Strict().DecodeString(resp.String("data.base64EncodeContent"))
	if decodeErr != nil || len(pdf) == 0 {
		return ShippingLabel{}, j.Refused(resp, "label", "")
	}
	return ShippingLabel{Contents: pdf, MimeType: "application/pdf"}, nil
}

func (j *jntProvider) Track(ctx context.Context, trackingNumber, _ string) (TrackingUpdate, error) {
	resp, err := j.call(ctx, "track", "logistics/trace", map[string]any{"billCodes": trackingNumber})
	if err != nil {
		return TrackingUpdate{}, err
	}
	scans := jntScans(resp.Path("data.0.details"))
	if len(scans) == 0 {
		return TrackingUpdate{TrackingNumber: trackingNumber, Status: StatusCreated}, nil
	}
	latest := scans[0]
	for _, scan := range scans[1:] {
		if str(scan["scanTime"]) > str(latest["scanTime"]) {
			latest = scan
		}
	}
	return j.update(ctx, trackingNumber, latest), nil
}

func (j *jntProvider) Cancel(ctx context.Context, trackingNumber, externalID string) error {
	business, err := j.business()
	if err != nil {
		return err
	}
	business["orderType"] = 2
	business["txlogisticId"] = firstNonEmpty(externalID, trackingNumber)
	business["reason"] = "Cancelled by merchant"
	_, err = j.call(ctx, "cancel", "order/cancelOrder", business)
	return err
}

// VerifyWebhook recomputes the header digest over the pushed bizContent (see the TODO above).
func (j *jntProvider) VerifyWebhook(request WebhookRequest) bool {
	content := str(request.Input("bizContent"))
	digest := request.HeaderValue("digest")
	key := j.Optional("private_key")
	return key != "" && content != "" && digest != "" && subtle.ConstantTimeCompare([]byte(jntSign(content+key)), []byte(digest)) == 1
}

// ParseWebhook reads a track push: one bizContent with the waybill and its scans; each scan is one update.
func (j *jntProvider) ParseWebhook(ctx context.Context, request WebhookRequest) []TrackingUpdate {
	content, _ := decodeJSON([]byte(str(request.Input("bizContent"))))
	billCode := str(dig(content, "billCode"))
	if billCode == "" {
		return nil
	}
	var updates []TrackingUpdate
	for _, scan := range jntScans(dig(content, "details")) {
		updates = append(updates, j.update(ctx, billCode, scan))
	}
	return updates
}

// WebhookAcknowledgement is exactly the reply J&T's push protocol expects.
func (j *jntProvider) WebhookAcknowledgement() map[string]any {
	return map[string]any{"code": "1", "msg": "success", "data": "SUCCESS"}
}

// jntScans are the scans that are objects, oldest first by scanTime.
func jntScans(details any) []map[string]any {
	list, _ := details.([]any)
	var scans []map[string]any
	for _, item := range list {
		if scan, ok := item.(map[string]any); ok {
			scans = append(scans, scan)
		}
	}
	sort.SliceStable(scans, func(a, b int) bool { return str(scans[a]["scanTime"]) < str(scans[b]["scanTime"]) })
	return scans
}

func (j *jntProvider) update(ctx context.Context, billCode string, scan map[string]any) TrackingUpdate {
	code := scan["scanTypeCode"]
	if code == nil {
		code = scan["scanType"]
	}
	scanTime := str(scan["scanTime"])
	var at time.Time
	if scanTime != "" {
		at = parseTime(scanTime, j.Location)
	}
	note := ""
	if v, ok := scan["probleDescription"]; ok && v != nil {
		note = cut(str(v), 200)
	}
	return TrackingUpdate{
		TrackingNumber: billCode, CarrierStatus: str(code), Status: j.MapStatus(ctx, jntStatusMap, str(code), ""),
		OccurredAt: at, EventKey: billCode + ":" + str(code) + ":" + scanTime, Note: note,
	}
}

// url is J&T's address for a path. Its sandbox counts a call toward "joint debugging" only with
// the account's `?uuid=` (Sandbox Mgt page); production has no uuid.
func (j *jntProvider) url(path string) (string, error) {
	target, err := j.URL(path)
	if err != nil {
		return "", err
	}
	if uuid := j.Optional("uuid"); uuid != "" {
		target += "?uuid=" + rawURLEncode(uuid)
	}
	return target, nil
}

// business is the customer code and the business digest order calls carry.
func (j *jntProvider) business() (map[string]any, error) {
	code, err := j.Setting("customer_code")
	if err != nil {
		return nil, err
	}
	password, err := j.Setting("customer_password")
	if err != nil {
		return nil, err
	}
	key, err := j.Setting("private_key")
	if err != nil {
		return nil, err
	}
	sum := md5.Sum([]byte(password + jntPasswordSalt))
	cipher := strings.ToUpper(hex.EncodeToString(sum[:]))
	return map[string]any{"customerCode": code, "digest": jntSign(code + cipher + key)}, nil
}

func jntSign(value string) string {
	sum := md5.Sum([]byte(value))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func (j *jntProvider) call(ctx context.Context, operation, path string, biz map[string]any) (*Response, error) {
	biz = compact(biz)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(biz); err != nil {
		return nil, NewRefused("jnt " + operation + ": " + err.Error())
	}
	content := strings.TrimRight(buf.String(), "\n")
	target, err := j.url(path)
	if err != nil {
		return nil, err
	}
	account, err := j.Setting("api_account")
	if err != nil {
		return nil, err
	}
	key, err := j.Setting("private_key")
	if err != nil {
		return nil, err
	}
	header := http.Header{}
	header.Set("apiAccount", account)
	header.Set("digest", jntSign(content+key))
	header.Set("timestamp", strconv.FormatInt(time.Now().UnixMilli(), 10))
	resp, err := j.Send(ctx, Request{
		Operation: operation, Method: http.MethodPost, URL: target, Header: header,
		Body: map[string]any{"bizContent": content}, Form: true, LogBody: biz,
	})
	if err != nil {
		return nil, err
	}
	if resp.Failed() || resp.String("code") != "1" {
		return nil, j.Refused(resp, operation, "")
	}
	return resp, nil
}
