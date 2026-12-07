package couriers

import (
	"context"
	"crypto/md5"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// BostaAllowOpenNote is written for the courier when the shopper may open the parcel before accepting it.
const BostaAllowOpenNote = "ALLOWED TO OPEN BEFORE ACCEPTING - يسمح بفتح الشحنة قبل الاستلام"

const (
	bostaTypeDeliver      = 10 // `type` 10 = Deliver (CD)
	bostaTypeReturnPickup = 25 // `type` 25 = CRP, customer return pickup (CD)
	lookupTTL             = 24 * time.Hour
)

// Our governorate → Bosta's city `code` (GET /cities).
var bostaCityCodes = map[string]string{
	"cairo": "EG-01", "alexandria": "EG-02", "beheira": "EG-04", "dakahlia": "EG-05", "qalyubia": "EG-06",
	"gharbia": "EG-07", "kafr_el_sheikh": "EG-08", "monufia": "EG-09", "sharqia": "EG-10", "ismailia": "EG-11",
	"suez": "EG-12", "port_said": "EG-13", "damietta": "EG-14", "faiyum": "EG-15", "beni_suef": "EG-16",
	"asyut": "EG-17", "sohag": "EG-18", "minya": "EG-19", "qena": "EG-20", "aswan": "EG-21", "luxor": "EG-22",
	"red_sea": "EG-23", "new_valley": "EG-24", "giza": "EG-25", "south_sinai": "EG-26", "north_sinai": "EG-27",
	"matrouh": "EG-28",
}

// Bosta's `state` codes, as listed in get-delivery-status-via-webhook.
var bostaStatusMap = map[string]TrackingStatus{
	"10":  StatusCreated,        // Pickup requested (New)
	"11":  StatusCreated,        // Waiting for route
	"20":  StatusCreated,        // Route assigned
	"21":  StatusPickedUp,       // Picked up from business
	"22":  StatusReturning,      // Picking up from consignee (return / exchange leg)
	"23":  StatusReturning,      // Picked up from consignee
	"24":  StatusInTransit,      // Received at warehouse
	"25":  StatusInTransit,      // Fulfilled
	"30":  StatusInTransit,      // In transit between hubs
	"40":  StatusUnknown,        // Picking up (cash collection orders only: never ours)
	"41":  StatusOutForDelivery, // Picked up (out for delivery / out for return)
	"45":  StatusDelivered,
	"46":  StatusReturned,       // Returned to business
	"47":  StatusDeliveryFailed, // Exception (exceptionCode says why)
	"48":  StatusCancelled,      // Terminated
	"49":  StatusCancelled,      // Canceled
	"60":  StatusReturned,       // Returned to stock
	"100": StatusLost,
	"101": StatusDamaged,
	"102": StatusOnHold,  // Investigation
	"103": StatusOnHold,  // Awaiting your action
	"104": StatusUnknown, // Archived
	"105": StatusOnHold,  // On hold
}

// A pickup request's `state` that ends the visit; anything else still means a visit to come.
var (
	bostaPickupDone = map[string]bool{"Picked up": true, "Picked Up": true, "Received at warehouse": true}
	bostaPickupOff  = map[string]bool{"Canceled": true, "Cancelled": true, "Exception": true, "Failed": true}
)

// bostaProvider is Bosta, from its official OpenAPI spec (https://docs.bosta.co/api/api.yaml,
// v2.0.0) and how-to pages. Auth: the API key itself in `Authorization` (Dashboard → Settings →
// API Integration; cancelling needs a Full Access key).
//
// Fragile: Bosta has no fragile flag on a delivery (`hasFragileItems` exists only on pickup
// requests), so the fragile note travels in `notes` and the package description. Insurance is a
// business-level plan at Bosta; per parcel we send the declared value in `goodsInfo.amount`.
//
// Sandbox: Bosta staging (stg-app.bosta.co, from Bosta's own PHP SDK). Ask Bosta
// (help@bosta.co) for a staging key.
//
// Allow-open-on-delivery: sent as `allowToOpenPackage`, which Bosta accepts only with
// `deliveryImages` (an ALLOW_TO_OPEN_THE_PACKAGE entry of 1–10 photo URLs). The instruction also
// stays in `notes` for the courier.
//
// TODO(bosta): the JSON key holding the mass-AWB base64 PDF isn't in the spec; Label reads `data`
// and checks it decodes to a PDF — confirm against a real response.
//
// Address: Bosta wants a district on every drop-off (`districtId`, or `districtName` with
// `cityId`). Our governorate maps to Bosta's city by its code (GET /cities, EG-01…EG-28), and the
// town the shopper typed is matched to that city's districts (GET /cities/{cityId}/districts,
// Arabic or English, cached a day); unmatched, it goes as `districtName` with the `cityId`.
type bostaProvider struct{ BaseProvider }

func (b *bostaProvider) StatusMap() map[string]TrackingStatus { return bostaStatusMap }

func (b *bostaProvider) BooksReturnPickups() bool { return true }

func (b *bostaProvider) auth() (http.Header, error) {
	key, err := b.Setting("api_key")
	if err != nil {
		return nil, err
	}
	return http.Header{"Authorization": {key}}, nil
}

func (b *bostaProvider) send(ctx context.Context, operation, method, path string, body map[string]any) (*Response, error) {
	target, err := b.URL(path)
	if err != nil {
		return nil, err
	}
	header, err := b.auth()
	if err != nil {
		return nil, err
	}
	return b.Send(ctx, Request{Operation: operation, Method: method, URL: target, Header: header, Body: body})
}

func (b *bostaProvider) CreateShipment(ctx context.Context, request ShipmentRequest) (BookedShipment, error) {
	return b.book(ctx, request, bostaTypeDeliver, "create")
}

// CreateReturnPickup is a customer return pickup (CRP, `type` 25): the courier collects the
// returned parcel from the shopper and brings it back. No money changes hands at the door (`cod`
// 0: refund the shopper yourself); the waybill note goes in `returnNotes`.
//
// TODO(bosta): confirm in sandbox that a CRP takes the shopper's address in `dropOffAddress` and
// returns to `businessLocationId` / `returnAddress`.
func (b *bostaProvider) CreateReturnPickup(ctx context.Context, request ShipmentRequest) (BookedShipment, error) {
	return b.book(ctx, request, bostaTypeReturnPickup, "create_return")
}

func (b *bostaProvider) book(ctx context.Context, request ShipmentRequest, kind int, operation string) (BookedShipment, error) {
	first, last, _ := strings.Cut(strings.TrimSpace(request.ReceiverName), " ")
	returning := kind == bostaTypeReturnPickup

	address := map[string]any{
		"firstLine":      request.AddressLine,
		"secondLine":     request.Area,
		"city":           request.City,
		"buildingNumber": request.Building,
		"floor":          request.Floor,
		"apartment":      request.Apartment,
	}
	district, err := b.district(ctx, request)
	if err != nil {
		return BookedShipment{}, err
	}
	for k, v := range district {
		address[k] = v
	}
	receiver := map[string]any{"firstName": first, "lastName": last, "phone": request.ReceiverPhone, "secondPhone": request.ReceiverSecondPhone}

	cod := request.CashOnDelivery.major()
	if returning {
		cod = 0
	}
	allowNote := ""
	if request.AllowOpen {
		allowNote = BostaAllowOpenNote
	}
	body := map[string]any{
		"type": kind,
		"cod":  cod,
		"specs": map[string]any{"packageType": "Parcel", "packageDetails": map[string]any{
			"itemsCount": request.Pieces, "description": cut(noted(request.WaybillNote, request.Description, " — "), 500),
		}},
		"dropOffAddress":     compactEmpty(address),
		"receiver":           compactEmpty(receiver),
		"notes":              noted(request.WaybillNote, allowNote, " / "),
		"businessReference":  request.Reference,
		"goodsInfo":          map[string]any{"amount": request.DeclaredValue.major()},
		"businessLocationId": orNil(b.Optional("business_location_id")),
	}
	if returning && request.WaybillNote != "" {
		body["returnNotes"] = request.WaybillNote
	}
	if request.AllowOpen && !returning {
		// printed on the AWB as "Open package"; Bosta refuses it without 1–10 photos (errorCode 2150)
		body["allowToOpenPackage"] = true
		if len(request.PhotoURLs) > 0 {
			photos := request.PhotoURLs
			if len(photos) > 10 {
				photos = photos[:10]
			}
			body["deliveryImages"] = []any{map[string]any{"type": "ALLOW_TO_OPEN_THE_PACKAGE", "images": photos}}
		}
	}

	resp, err := b.send(ctx, operation, http.MethodPost, "deliveries?apiVersion=1", compact(body))
	if err != nil {
		return BookedShipment{}, err
	}
	if resp.Failed() || resp.Path("success") == false || !truthy(resp.Path("data.trackingNumber")) {
		return BookedShipment{}, b.Refused(resp, operation, "")
	}
	return BookedShipment{ExternalID: resp.String("data._id"), TrackingNumber: resp.String("data.trackingNumber")}, nil
}

func (b *bostaProvider) Label(ctx context.Context, trackingNumber, _ string) (ShippingLabel, error) {
	resp, err := b.send(ctx, "label", http.MethodPost, "deliveries/mass-awb", map[string]any{
		"trackingNumbers": trackingNumber, "requestedAwbType": "A6", "lang": "en",
	})
	if err != nil {
		return ShippingLabel{}, err
	}
	if resp.Failed() {
		return ShippingLabel{}, b.Refused(resp, "label", "")
	}
	encoded, isString := resp.Path("data").(string)
	pdf, decodeErr := base64.StdEncoding.Strict().DecodeString(encoded)
	if !isString || decodeErr != nil || !strings.HasPrefix(string(pdf), "%PDF") {
		return ShippingLabel{}, NewRefused("bosta label: response did not carry a base64 PDF in `data` (see BostaProvider TODO)")
	}
	return ShippingLabel{Contents: pdf, MimeType: "application/pdf"}, nil
}

func (b *bostaProvider) Track(ctx context.Context, trackingNumber, _ string) (TrackingUpdate, error) {
	resp, err := b.send(ctx, "track", http.MethodGet, "deliveries/business/"+rawURLEncode(trackingNumber), nil)
	if err != nil {
		return TrackingUpdate{}, err
	}
	if resp.Failed() {
		return TrackingUpdate{}, b.Refused(resp, "track", "")
	}
	code := resp.Path("data.state.code")
	if code == nil {
		code = resp.Path("state.code")
	}
	return TrackingUpdate{TrackingNumber: trackingNumber, CarrierStatus: str(code), Status: b.MapStatus(ctx, bostaStatusMap, str(code), "")}, nil
}

func (b *bostaProvider) Cancel(ctx context.Context, trackingNumber, _ string) error {
	resp, err := b.send(ctx, "cancel", http.MethodDelete, "deliveries/business/"+rawURLEncode(trackingNumber)+"/terminate", nil)
	if err != nil {
		return err
	}
	if resp.Failed() || resp.Path("success") == false {
		return b.Refused(resp, "cancel", "")
	}
	return nil
}

// VerifyWebhook: Bosta signs nothing; it sends back the Authorization value set on the
// dashboard's webhook. No secret configured means every call is refused.
func (b *bostaProvider) VerifyWebhook(request WebhookRequest) bool {
	secret := b.Optional("webhook_secret")
	return secret != "" && subtle.ConstantTimeCompare([]byte(secret), []byte(request.HeaderValue("Authorization"))) == 1
}

// ParseWebhook: fired on status changes only (not on creation). There is no event id: the key is
// the delivery, its state and Bosta's `timeStamp` (epoch ms), which together identify one change.
func (b *bostaProvider) ParseWebhook(ctx context.Context, request WebhookRequest) []TrackingUpdate {
	tracking := str(request.Input("trackingNumber"))
	state := str(request.Input("state"))
	if tracking == "" || state == "" {
		return nil
	}
	stamp := request.Input("timeStamp")
	var at time.Time
	if ms, ok := numeric(stamp); ok {
		at = time.UnixMilli(int64(ms)).UTC()
	}
	id := tracking
	if v := request.Input("_id"); truthy(v) {
		id = str(v)
	}
	note := ""
	if reason := request.Input("exceptionReason"); truthy(reason) {
		note = cut(str(reason), 200)
	}
	return []TrackingUpdate{{
		TrackingNumber: tracking, CarrierStatus: state, Status: b.MapStatus(ctx, bostaStatusMap, state, ""),
		OccurredAt: at, EventKey: strings.Join([]string{id, state, str(stamp)}, ":"), Note: note,
	}}
}

// district is the district part of a drop-off address: Bosta's districtId when the shopper's town
// (or area) matches one of the city's districts, else their town as districtName with the cityId.
// Nothing when the governorate has no Bosta city.
func (b *bostaProvider) district(ctx context.Context, request ShipmentRequest) (map[string]any, error) {
	cityID, err := b.cityID(ctx, request.Governorate)
	if err != nil || cityID == "" {
		return map[string]any{}, err
	}
	districts, err := b.districts(ctx, cityID)
	if err != nil {
		return nil, err
	}
	for _, typed := range []string{request.Locality, request.Area} {
		if typed == "" {
			continue
		}
		if id := matchBostaDistrict(districts, typed); id != "" {
			return map[string]any{"districtId": id}, nil
		}
	}
	return map[string]any{"districtName": firstNonEmpty(request.Locality, request.Area, request.City), "cityId": cityID}, nil
}

// cityID is Bosta's id for our governorate, by its city code (GET /cities, cached a day).
func (b *bostaProvider) cityID(ctx context.Context, governorate string) (string, error) {
	code, ok := bostaCityCodes[governorate]
	if !ok {
		return "", nil
	}
	base, err := b.Setting("base_url")
	if err != nil {
		return "", err
	}
	list, err := b.lookup(ctx, "bosta:cities:"+md5Hex(base), "cities", "cities", func(json any) []any {
		cities, _ := dig(json, "data.list").([]any)
		return cities
	})
	if err != nil {
		return "", err
	}
	for _, city := range list {
		if str(dig(city, "code")) == code {
			return str(dig(city, "_id")), nil
		}
	}
	return "", nil
}

// districts is one city's districts (GET /cities/{cityId}/districts, cached a day), those Bosta delivers to.
func (b *bostaProvider) districts(ctx context.Context, cityID string) ([]any, error) {
	base, err := b.Setting("base_url")
	if err != nil {
		return nil, err
	}
	return b.lookup(ctx, "bosta:districts:"+md5Hex(base+cityID), "districts", "cities/"+cityID+"/districts", func(json any) []any {
		all, _ := dig(json, "data").([]any)
		var kept []any
		for _, d := range all {
			m, ok := d.(map[string]any)
			if !ok || m["dropOffAvailability"] == false {
				continue
			}
			if _, has := m["districtId"]; has {
				kept = append(kept, d)
			}
		}
		return kept
	})
}

// lookup is a reference list from Bosta, kept a day. A failed or odd answer isn't kept and reads
// as empty: the booking then goes without the district and Bosta says what it misses.
func (b *bostaProvider) lookup(ctx context.Context, key, operation, path string, read func(any) []any) ([]any, error) {
	var cached []any
	if raw, ok := b.Cache.Get(ctx, key); ok {
		if decoded, ok := decodeJSON(raw); ok {
			cached, _ = decoded.([]any)
			return cached, nil
		}
	}
	resp, err := b.send(ctx, operation, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	var list []any
	if resp.Successful() {
		switch resp.JSON().(type) {
		case map[string]any, []any:
			list = read(resp.JSON())
		}
	}
	if len(list) == 0 {
		return nil, nil
	}
	cacheSetJSON(ctx, b.Cache, key, list, lookupTTL)
	return list, nil
}

// matchBostaDistrict is the district a typed town names: the same name as a district (Arabic or
// English, spelling evened out, Bosta's bracketed aside ignored), else as a zone. Never a partial
// match: "Cairo" is not "Cairo Airport".
func matchBostaDistrict(districts []any, typed string) string {
	needle := plainPlaceName(typed)
	if needle == "" {
		return ""
	}
	for _, keys := range [][]string{{"districtName", "districtOtherName"}, {"zoneName", "zoneOtherName"}} {
		for _, d := range districts {
			for _, k := range keys {
				if plainPlaceName(str(dig(d, k))) == needle {
					return str(dig(d, "districtId"))
				}
			}
		}
	}
	return ""
}

// --- the courier's visit to your location (Pickup Requests): one a day collects every parcel booked with Bosta ---

// PickupDates is GET /pickups/available-dates: the days Bosta's courier can come. Bosta drops
// today once its cut-off has passed.
func (b *bostaProvider) PickupDates(ctx context.Context) ([]time.Time, error) {
	resp, err := b.send(ctx, "pickup_dates", http.MethodGet, "pickups/available-dates?days=5", nil)
	if err != nil {
		return nil, err
	}
	if resp.Failed() || resp.Path("success") == false {
		return nil, b.Refused(resp, "pickup_dates", "")
	}
	days, _ := resp.Path("data").([]any)
	dates := []time.Time{}
	for _, day := range days {
		if date, ok := b.pickupDate(day); ok {
			dates = append(dates, date)
		}
	}
	return dates, nil
}

// FindPickup looks through the business's pickup requests (GET /pickups, newest first) for an
// open one on that day, made by us or in Bosta's app.
func (b *bostaProvider) FindPickup(ctx context.Context, date time.Time) (*PickupState, error) {
	resp, err := b.send(ctx, "pickups", http.MethodGet, "pickups?page=1&limit=50&sortBy=-updatedAt", nil)
	if err != nil {
		return nil, err
	}
	if resp.Failed() || resp.Path("success") == false {
		return nil, b.Refused(resp, "pickups", "")
	}
	rows, _ := resp.Path("data.list").([]any)
	day := date.In(b.Location).Format(time.DateOnly)
	for _, row := range rows {
		m, ok := row.(map[string]any)
		if !ok {
			continue
		}
		if state, ok := b.readPickup(m); ok && state.Status == PickupRequested && !state.Date.IsZero() && state.Date.In(b.Location).Format(time.DateOnly) == day {
			return &state, nil
		}
	}
	return nil, nil
}

// RequestPickup is POST /pickups: the courier comes to the business location on that day.
func (b *bostaProvider) RequestPickup(ctx context.Context, request PickupRequest) (PickupState, error) {
	location, err := b.businessLocationID(ctx)
	if err != nil {
		return PickupState{}, err
	}
	body := map[string]any{
		"businessLocationId": location,
		"scheduledDate":      request.Date.In(b.Location).Format(time.DateOnly),
		"numberOfParcels":    max(1, request.Parcels),
		"packageType":        "Normal",
		"hasFragileItems":    request.Fragile,
		"notes":              cut(request.Note, 200),
	}
	if contact := compactEmpty(map[string]any{"name": request.ContactName, "phone": request.ContactPhone}); len(contact) > 0 {
		body["contactPerson"] = contact
	}
	if len(request.TrackingNumbers) > 0 {
		body["trackingNumbers"] = request.TrackingNumbers
	}
	resp, err := b.send(ctx, "pickup_create", http.MethodPost, "pickups", compactEmpty(body))
	if err != nil {
		return PickupState{}, err
	}
	data, _ := resp.Path("data").(map[string]any)
	state, ok := b.readPickup(data)
	if resp.Failed() || resp.Path("success") == false || !ok {
		return PickupState{}, b.Refused(resp, "pickup_create", "")
	}
	return state, nil
}

// Pickup reads one visit. A visit called off is deleted, not marked: Bosta then answers 400
// "Pickup request with id: … is not found.", read as cancelled.
func (b *bostaProvider) Pickup(ctx context.Context, id string) (PickupState, error) {
	resp, err := b.send(ctx, "pickup_view", http.MethodGet, "pickups/"+rawURLEncode(id), nil)
	if err != nil {
		return PickupState{}, err
	}
	if resp.StatusCode == http.StatusBadRequest && strings.Contains(strings.ToLower(resp.String("message")), "not found") {
		return PickupState{ID: id, Status: PickupCancelled, CarrierState: "Deleted"}, nil
	}
	data, _ := resp.Path("data").(map[string]any)
	state, ok := b.readPickup(data)
	if resp.Failed() || !ok {
		return PickupState{}, b.Refused(resp, "pickup_view", "")
	}
	return state, nil
}

func (b *bostaProvider) CancelPickup(ctx context.Context, id string) error {
	resp, err := b.send(ctx, "pickup_cancel", http.MethodDelete, "pickups/"+rawURLEncode(id), nil)
	if err != nil {
		return err
	}
	if resp.Failed() || resp.Path("success") == false {
		return b.Refused(resp, "pickup_cancel", "")
	}
	return nil
}

// readPickup is one pickup request as Bosta returns it.
func (b *bostaProvider) readPickup(row map[string]any) (PickupState, bool) {
	id := str(row["_id"])
	if id == "" {
		return PickupState{}, false
	}
	state := str(row["state"])
	status := PickupRequested // Requested, Route Assigned, Picking up…: still to come
	switch {
	case bostaPickupDone[state]:
		status = PickupPickedUp
	case bostaPickupOff[state]:
		status = PickupCancelled
	}
	date, ok := b.pickupDate(row["scheduledDate"])
	if !ok {
		date, _ = b.pickupDate(row["initialScheduledDate"])
	}
	slot := ""
	if v, has := row["scheduledTimeSlot"]; has && v != nil {
		slot = str(v)
	}
	return PickupState{ID: id, Status: status, CarrierState: state, Date: date, TimeSlot: slot}, true
}

var (
	isoDay      = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})`)
	monthFirst  = regexp.MustCompile(`^(\d{2})-(\d{2})-(\d{4})`)
	shortSpoken = regexp.MustCompile(`^\w{3}, (\d{1,2}) (\w{3})`)
)

// pickupDate is a day as Bosta writes it, read in the shop's time zone: "2026-12-08",
// "2026-12-08T00:00:00.000Z" (a pickup in full), "12-08-2026, 03:00:00" (the list's month-first
// form) or "Mon, 25 Oct." (the spec's example, the coming one).
func (b *bostaProvider) pickupDate(value any) (time.Time, bool) {
	text := strings.TrimSpace(str(value))
	if m := isoDay.FindStringSubmatch(text); m != nil {
		t, err := time.ParseInLocation(time.DateOnly, m[1], b.Location)
		return t, err == nil
	}
	if m := monthFirst.FindStringSubmatch(text); m != nil {
		t, err := time.ParseInLocation(time.DateOnly, m[3]+"-"+m[1]+"-"+m[2], b.Location)
		return t, err == nil
	}
	if m := shortSpoken.FindStringSubmatch(text); m != nil {
		now := time.Now().In(b.Location)
		t, err := time.ParseInLocation("2 Jan 2006", m[1]+" "+m[2]+" "+now.Format("2006"), b.Location)
		if err != nil {
			return time.Time{}, false
		}
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, b.Location)
		if t.Before(today) {
			t = t.AddDate(1, 0, 0)
		}
		return t, true
	}
	return time.Time{}, false
}

// businessLocationID is where the courier collects: the business_location_id setting, else
// Bosta's default location (GET /pickup-locations, cached a day).
func (b *bostaProvider) businessLocationID(ctx context.Context) (string, error) {
	if set := b.Optional("business_location_id"); set != "" {
		return set, nil
	}
	base, err := b.Setting("base_url")
	if err != nil {
		return "", err
	}
	key, err := b.Setting("api_key")
	if err != nil {
		return "", err
	}
	locations, err := b.lookup(ctx, "bosta:pickup-locations:"+md5Hex(base+key), "pickup_locations", "pickup-locations", func(json any) []any {
		list, _ := dig(json, "data.list").([]any)
		return list
	})
	if err != nil {
		return "", err
	}
	var chosen any
	for _, l := range locations {
		if m, ok := l.(map[string]any); ok && truthy(m["isDefault"]) {
			chosen = l
			break
		}
	}
	if chosen == nil && len(locations) > 0 {
		chosen = locations[0]
	}
	if id := str(dig(chosen, "_id")); id != "" {
		return id, nil
	}
	return "", NewRefused("bosta pickup: no business location (Bosta → Settings → Locations)")
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}
