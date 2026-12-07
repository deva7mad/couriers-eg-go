package couriers

import (
	"context"
	"crypto/subtle"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
)

// `status:subStatus`, every pair Fincart's docs list for delivery, return and exchange orders.
var fincartStatusMap = map[string]TrackingStatus{
	"pending:new":                                          StatusCreated,
	"pending:ready":                                        StatusCreated, // a return, waiting for the courier
	"pending:duplicate":                                    StatusOnHold,  // held in Fincart's Action Center
	"pending:missing area":                                 StatusOnHold,
	"pending:missing tracking":                             StatusOnHold,
	"processing:picked up":                                 StatusPickedUp,
	"processing:at courier hub":                            StatusInTransit,
	"processing:out for delivery":                          StatusOutForDelivery,
	"processing:out for exchange":                          StatusOutForDelivery,
	"processing:out for return":                            StatusReturning, // on the way to collect from the shopper
	"processing:failed attempt":                            StatusDeliveryFailed,
	"processing:returned to courier":                       StatusReturning, // a return, collected from the shopper
	"processing:exchanged & returned to courier":           StatusReturning,
	"successful:delivered to customer":                     StatusDelivered,
	"successful:returned to merchant":                      StatusReturned,
	"successful:exchanged & returned to merchant":          StatusReturned,
	"unsuccessful:delivery failed & returned to merchant":  StatusReturned,
	"unsuccessful:delivery failed & returned to merchants": StatusReturned, // get-order-logs' spelling
	"unsuccessful:exchange failed & returned to merchant":  StatusReturned,
	"unsuccessful:return failed":                           StatusDeliveryFailed,
	"unsuccessful:problematic":                             StatusOnHold,
	"cancelled:cancelled":                                  StatusCancelled,
}

// fincartProvider is Fincart (fincart.io), an aggregator: one API books 25+ couriers and Fincart
// picks the courier itself (`instaShip`), so the courier it chose comes back on the booking.
// Built from Fincart's API docs (https://fincart.gitbook.io/fincart-api, read in full on 2026-12-07).
//
// Auth: the merchant portal's access token as the bare `Authorization` value. Hosts: production
// https://api.fincart.io; https://api.dev.fincart.io as the sandbox. Pricing: no pricing endpoint
// is documented, so Quote is the rate card (if any).
//
// Address: Fincart wants its own city and area names (GET /merchant/config/gov, cached a day).
// Our governorate is matched to Fincart's by name (either language), and the town the shopper
// typed to one of its areas (the whole name, else the part after "District - "); unmatched, the
// area named after the governorate stands in, else the booking is refused.
//
// Pickup: every order names the merchant's `pickupLocationId` (`returnLocationId` on a return):
// the pickup_location_id setting, else the default location from GET /merchant/locations (cached
// a day). Fragile: no flag, so the waybill note leads the description and the shippingNotes.
// Declared value / insurance / weight: no create field, so nothing is sent. Allow-open:
// `openPackageAllowed`, which needs `images` (the products' photos).
//
// Booking: a 201 can still hold the order back for review (`orderSubStatus` "duplicate" or
// "missing tracking", no courier yet). It is booked all the same; the courier's tracking number
// (`externalId`) is ours when there is one, else Fincart's `orderCode`.
//
// TODO(fincart): `courierID` appears only in the bulk-create example and no endpoint lists
// couriers: a request's Courier is sent only when it is already a Fincart courier id.
// TODO(fincart): the areas list gives `name_en` and `label_en` (they differ); the create examples
// don't say which one `area` takes. `name_en` is sent: confirm with Fincart.
// TODO(fincart): the docs' `Authorization` is the bare token everywhere except the
// set-default-location page; the bare token is used here.
type fincartProvider struct{ BaseProvider }

func (f *fincartProvider) StatusMap() map[string]TrackingStatus { return fincartStatusMap }

func (f *fincartProvider) BooksReturnPickups() bool { return true }

func (f *fincartProvider) send(ctx context.Context, operation, method, path string, body map[string]any) (*Response, error) {
	target, err := f.URL(path)
	if err != nil {
		return nil, err
	}
	token, err := f.Setting("api_token")
	if err != nil {
		return nil, err
	}
	return f.Send(ctx, Request{Operation: operation, Method: method, URL: target, Header: http.Header{"Authorization": {token}}, Body: body})
}

func (f *fincartProvider) CreateShipment(ctx context.Context, request ShipmentRequest) (BookedShipment, error) {
	return f.book(ctx, request, false, "create")
}

// CreateReturnPickup is `orderType: return`: the courier collects the parcel from the shopper and
// brings it to `returnLocationId`, no cash.
func (f *fincartProvider) CreateReturnPickup(ctx context.Context, request ShipmentRequest) (BookedShipment, error) {
	return f.book(ctx, request, true, "create_return")
}

var fincartCourierID = regexp.MustCompile(`(?i)^[a-f0-9]{24}$`)

func (f *fincartProvider) book(ctx context.Context, request ShipmentRequest, returning bool, operation string) (BookedShipment, error) {
	city, area, err := f.place(ctx, request)
	if err != nil {
		return BookedShipment{}, err
	}
	if city == "" {
		return BookedShipment{}, NewRefused("fincart " + operation + ": no Fincart area matches the shopper's town in governorate '" + request.Governorate + "'")
	}
	location, err := f.pickupLocationID(ctx)
	if err != nil {
		return BookedShipment{}, err
	}
	cod := request.CashOnDelivery.Minor
	if returning {
		cod = 0
	}
	allowOpen := request.AllowOpen && !returning
	var address []string
	for _, part := range []string{request.AddressLine, request.Building, request.Floor, request.Apartment, request.Locality} {
		if part != "" {
			address = append(address, part)
		}
	}
	allowNote := ""
	if allowOpen {
		allowNote = BostaAllowOpenNote
	}
	customer := map[string]any{
		"name":          request.ReceiverName,
		"phone":         localPhone(request.ReceiverPhone),
		"address":       map[string]any{"addressLine": strings.Join(address, ", "), "city": city, "area": area},
		"shippingNotes": noted(request.WaybillNote, allowNote, " / "),
	}
	if request.ReceiverSecondPhone != "" {
		customer["backupPhone"] = localPhone(request.ReceiverSecondPhone)
	}
	paymentType := "without_cash_collection"
	switch {
	case returning:
		paymentType = "without_cash_refund"
	case cod > 0:
		paymentType = "with_cash_collection"
	}
	var amount any = 0
	if cod > 0 {
		amount = float64(cod) / 100
	}
	order := map[string]any{
		"paymentType":        paymentType,
		"packageType":        "parcel",
		"amount":             amount,
		"noOfItems":          max(1, request.Pieces),
		"description":        noted(request.WaybillNote, request.Description, " — "),
		"openPackageAllowed": allowOpen,
		"referenceNumber":    request.Reference,
		"serviceType":        firstNonEmpty(f.Optional("service_type"), "standard"),
	}
	if returning {
		order["returnLocationId"] = location
	} else {
		order["pickupLocationId"] = location
	}
	if allowOpen && len(request.PhotoURLs) > 0 {
		order["images"] = request.PhotoURLs
	}
	body := map[string]any{
		"instaShip":       true,
		"source":          "s2s",
		"orderType":       map[bool]string{true: "return", false: "delivery"}[returning],
		"customerDetails": customer,
		"orderDetails":    order,
	}
	if fincartCourierID.MatchString(request.Courier) {
		body["courierID"] = request.Courier
	}

	resp, err := f.send(ctx, operation, http.MethodPost, "v4/orders/create", body)
	if err != nil {
		return BookedShipment{}, err
	}
	id := resp.Path("data.orderId")
	if resp.Failed() || !truthy(id) {
		return BookedShipment{}, f.Refused(resp, operation, f.errors(resp))
	}
	tracking := firstNonEmpty(truthyString(resp.Path("data.externalId")), truthyString(resp.Path("data.orderCode")), request.Reference)
	return BookedShipment{ExternalID: str(id), TrackingNumber: tracking}, nil
}

// Label is POST /v4/orders/awb: a PDF, for pending orders only. The label_type setting picks
// paper (A5, Fincart's default), a6 or thermal.
func (f *fincartProvider) Label(ctx context.Context, _, externalID string) (ShippingLabel, error) {
	id, err := f.orderID(externalID, "label")
	if err != nil {
		return ShippingLabel{}, err
	}
	filters := map[string]any{"ids": []string{id}}
	if kind := f.Optional("label_type"); kind != "" {
		filters["type"] = kind
	}
	resp, err := f.send(ctx, "label", http.MethodPost, "v4/orders/awb", map[string]any{"filters": filters})
	if err != nil {
		return ShippingLabel{}, err
	}
	if resp.Failed() || !strings.HasPrefix(string(resp.Body), "%PDF") {
		return ShippingLabel{}, f.Refused(resp, "label", f.errors(resp))
	}
	return ShippingLabel{Contents: resp.Body, MimeType: "application/pdf"}, nil
}

// Track is GET /v4/orders/external/{id}: the order's status and subStatus; a failed attempt's
// reason is the note.
func (f *fincartProvider) Track(ctx context.Context, trackingNumber, externalID string) (TrackingUpdate, error) {
	id, err := f.orderID(externalID, "track")
	if err != nil {
		return TrackingUpdate{}, err
	}
	resp, err := f.send(ctx, "track", http.MethodGet, "v4/orders/external/"+rawURLEncode(id), nil)
	if err != nil {
		return TrackingUpdate{}, err
	}
	_, isObject := resp.Path("data").(map[string]any)
	_, isList := resp.Path("data").([]any)
	if resp.Failed() || !(isObject || isList) {
		return TrackingUpdate{}, f.Refused(resp, "track", f.errors(resp))
	}
	code := fincartStatusCode(resp.Path("data.status"), resp.Path("data.subStatus"))
	note := ""
	if reason, ok := resp.Path("data.rejectionReason").(string); ok && reason != "" {
		note = cut(reason, 200)
	}
	return TrackingUpdate{TrackingNumber: trackingNumber, CarrierStatus: code, Status: f.MapStatus(ctx, fincartStatusMap, code, note), Note: note}, nil
}

// Cancel is POST /v4/orders/cancel: only while the order is pending at Fincart.
func (f *fincartProvider) Cancel(ctx context.Context, _, externalID string) error {
	id, err := f.orderID(externalID, "cancel")
	if err != nil {
		return err
	}
	resp, err := f.send(ctx, "cancel", http.MethodPost, "v4/orders/cancel", map[string]any{"filters": map[string]any{"ids": []string{id}}})
	if err != nil {
		return err
	}
	status := resp.Path("data.status")
	if resp.Failed() || (status != nil && status != "success") {
		return f.Refused(resp, "cancel", f.errors(resp))
	}
	return nil
}

// VerifyWebhook: Fincart signs nothing; it sends the Secret Token set on the dashboard's Webhook
// Details as the bare Authorization header. No secret configured means every call is refused.
func (f *fincartProvider) VerifyWebhook(request WebhookRequest) bool {
	secret := f.Optional("webhook_secret")
	return secret != "" && subtle.ConstantTimeCompare([]byte(secret), []byte(request.HeaderValue("Authorization"))) == 1
}

// ParseWebhook reads one status per call (choose POST on the dashboard). The parcel is the
// courier's trackingNumber, else Fincart's orderNumber. No event id: the order, its status and
// statusUpdatedDate (epoch ms) identify one change.
func (f *fincartProvider) ParseWebhook(ctx context.Context, request WebhookRequest) []TrackingUpdate {
	tracking := firstNonEmpty(truthyString(request.Input("trackingNumber")), str(request.Input("orderNumber")))
	status := str(request.Input("status"))
	if tracking == "" || status == "" {
		return nil
	}
	code := fincartStatusCode(status, request.Input("subStatus"))
	updated := request.Input("statusUpdatedDate")
	var notes []string
	for _, key := range []string{"rejectionReason", "supportNote"} {
		if text, ok := request.Input(key).(string); ok && text != "" {
			notes = append(notes, text)
		}
	}
	note := cut(strings.Join(notes, " — "), 200)
	var at time.Time
	if ms, ok := numeric(updated); ok {
		at = time.UnixMilli(int64(ms)).UTC()
	}
	order := firstNonEmpty(truthyString(request.Input("orderId")), tracking)
	return []TrackingUpdate{{
		TrackingNumber: tracking, CarrierStatus: code, Status: f.MapStatus(ctx, fincartStatusMap, code, note),
		OccurredAt: at, EventKey: strings.Join([]string{order, code, str(updated)}, ":"), Note: note,
	}}
}

var whitespaceRun = regexp.MustCompile(`\s+`)

// fincartStatusCode: "Processing" + "At Courier Hub" (the order) and "processing" + "at courier
// hub" (the webhook) are one code.
func fincartStatusCode(status, subStatus any) string {
	clean := func(v any) string {
		return whitespaceRun.ReplaceAllString(strings.ToLower(strings.TrimSpace(str(v))), " ")
	}
	return clean(status) + ":" + clean(subStatus)
}

// place is Fincart's city and area names for the parcel: the governorate by name, then the
// shopper's town (or area) among its areas, else the area named after the governorate. Empty
// when either is missing.
func (f *fincartProvider) place(ctx context.Context, request ShipmentRequest) (city, area string, err error) {
	governorate, ok := ParseGovernorate(request.Governorate)
	if !ok {
		return "", "", nil
	}
	governorates, err := f.governorates(ctx)
	if err != nil {
		return "", "", err
	}
	names := []string{plainPlaceName(governorate.Label(English)), plainPlaceName(governorate.Label(Arabic))}
	var match map[string]any
	for _, g := range governorates {
		theirs := []string{plainPlaceName(str(g["name"])), plainPlaceName(str(g["name_ar"]))}
		if intersects(names, theirs) {
			match = g
			break
		}
	}
	if match == nil {
		return "", "", nil
	}
	list, _ := match["areas"].([]any)
	var areas []map[string]any
	for _, a := range list {
		if m, ok := a.(map[string]any); ok && m["name_en"] != nil {
			areas = append(areas, m)
		}
	}
	for _, typed := range []string{request.Locality, request.Area, governorate.Label(Arabic), governorate.Label(English)} {
		if typed == "" {
			continue
		}
		if name := matchFincartArea(areas, typed); name != "" {
			return str(match["name"]), name, nil
		}
	}
	return "", "", nil
}

func intersects(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y {
				return true
			}
		}
	}
	return false
}

// matchFincartArea is the area a typed town names: the same name as an area or its label
// (English or Arabic, spelling evened out), else the same as the part after the dash ("Bab
// ElLouq" is "Abdeen - Bab ElLouq"). Never a partial match.
func matchFincartArea(areas []map[string]any, typed string) string {
	needle := plainPlaceName(typed)
	if needle == "" {
		return ""
	}
	whole := func(a map[string]any) []string {
		var out []string
		for _, k := range []string{"name_en", "name_ar", "label_en", "label_ar"} {
			out = append(out, plainPlaceName(str(a[k])))
		}
		return out
	}
	part := func(a map[string]any) []string {
		var out []string
		for _, k := range []string{"name_en", "name_ar"} {
			pieces := strings.Split(str(a[k]), " - ")
			out = append(out, plainPlaceName(pieces[len(pieces)-1]))
		}
		return out
	}
	for _, names := range []func(map[string]any) []string{whole, part} {
		for _, a := range areas {
			for _, name := range names(a) {
				if name == needle {
					return str(a["name_en"])
				}
			}
		}
	}
	return ""
}

// governorates is Fincart's governorates with their areas (GET /merchant/config/gov, cached a
// day). A failed or empty answer isn't kept.
func (f *fincartProvider) governorates(ctx context.Context) ([]map[string]any, error) {
	base, err := f.Setting("base_url")
	if err != nil {
		return nil, err
	}
	key := "fincart:governorates:" + md5Hex(base)
	var list []map[string]any
	if raw, ok := f.Cache.Get(ctx, key); ok {
		if decoded, ok := decodeJSON(raw); ok {
			return objects(decoded), nil
		}
	}
	resp, err := f.send(ctx, "areas", http.MethodGet, "merchant/config/gov", nil)
	if err != nil {
		return nil, err
	}
	if resp.Successful() {
		for _, g := range objects(resp.Path("body.governorates")) {
			if g["name"] != nil {
				list = append(list, g)
			}
		}
	}
	if len(list) > 0 {
		cacheSetJSON(ctx, f.Cache, key, list, lookupTTL)
	}
	return list, nil
}

// pickupLocationID is the pickup_location_id setting, else the merchant's default pickup location
// (GET /merchant/locations, cached a day).
func (f *fincartProvider) pickupLocationID(ctx context.Context) (string, error) {
	if set := f.Optional("pickup_location_id"); set != "" {
		return set, nil
	}
	base, err := f.Setting("base_url")
	if err != nil {
		return "", err
	}
	token, err := f.Setting("api_token")
	if err != nil {
		return "", err
	}
	key := "fincart:pickup-location:" + md5Hex(base+token)
	if raw, ok := f.Cache.Get(ctx, key); ok && len(raw) > 0 {
		return string(raw), nil
	}
	resp, err := f.send(ctx, "pickup_locations", http.MethodGet, "merchant/locations", nil)
	if err != nil {
		return "", err
	}
	var locations []map[string]any
	if resp.Successful() {
		for _, l := range objects(resp.Path("body")) {
			if l["_id"] != nil {
				locations = append(locations, l)
			}
		}
	}
	var chosen map[string]any
	for _, l := range locations {
		if l["is_default"] == true {
			chosen = l
			break
		}
	}
	if chosen == nil && len(locations) > 0 {
		chosen = locations[0]
	}
	if chosen == nil {
		return "", NewRefused("fincart pickup: no pickup location (Fincart portal → pickup locations)")
	}
	id := str(chosen["_id"])
	f.Cache.Set(ctx, key, []byte(id), lookupTTL)
	return id, nil
}

func (f *fincartProvider) orderID(externalID, operation string) (string, error) {
	if externalID == "" {
		return "", NewRefused("fincart " + operation + ": needs the Fincart order id")
	}
	return externalID, nil
}

// errors is Fincart's reasons for a refusal (`errors`: ["Invalid Phone"]), which say more than its
// `message` ("Bad Request Exception"); "" leaves it to `message`.
func (f *fincartProvider) errors(resp *Response) string {
	bag := resp.Path("errors")
	if _, isList := bag.([]any); !isList && !isMap(bag) {
		return ""
	}
	var kept []string
	for _, text := range flattenStrings(bag) {
		if text != "" {
			kept = append(kept, text)
		}
	}
	return strings.Join(kept, " ")
}

// objects keeps the JSON objects of a list.
func objects(v any) []map[string]any {
	list, _ := v.([]any)
	var out []map[string]any
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
