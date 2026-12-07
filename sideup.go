package couriers

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// Our governorate → SideUp's city id (GET /city). Cairo and Giza are one city at SideUp; North Sinai has none.
var sideUpCityIDs = map[string]int{
	"cairo": 30, "giza": 30, "alexandria": 1, "aswan": 18, "asyut": 14, "beheira": 9, "beni_suef": 11,
	"dakahlia": 6, "damietta": 10, "sharqia": 8, "faiyum": 12, "gharbia": 29, "ismailia": 2,
	"kafr_el_sheikh": 7, "luxor": 17, "matrouh": 21, "minya": 13, "monufia": 5, "new_valley": 22,
	"port_said": 3, "qalyubia": 55, "qena": 16, "red_sea": 60, "sohag": 15, "south_sinai": 64, "suez": 4,
}

// Our courier keys (CarrierID.Couriers) → SideUp's courier names (GET /courier).
var sideUpCouriers = map[string]string{"pdc": "PDC", "jnt": "Jt", "fedex": "Fedex", "aramex": "Aramex", "mylerz": "Mylerz", "smsa": "SMSA"}

// `shipment_status` values as SideUp's guide names them.
var sideUpStatusMap = map[string]TrackingStatus{
	"to_be_assigned":     StatusCreated, // booked, no courier yet
	"courier_pending":    StatusCreated, // waiting on the courier
	"to_be_picked":       StatusCreated, // assigned, waiting for the pickup
	"ready_to_be_picked": StatusCreated,
	"to_be_delivered":    StatusInTransit, // with the courier
	"delivered":          StatusDelivered,
	"returned":           StatusReturned,
	"cancelled":          StatusCancelled,
	"needs_action":       StatusOnHold, // SideUp asks the merchant to act
}

// sideUpProvider is SideUp (eg.sideup.co), an aggregator: one API books PDC, J&T, FedEx, Aramex,
// Mylerz and SMSA, so the courier is a parameter (ShipmentRequest.Courier). Built from SideUp's
// API guide (Merchant API) and checked against the live account on 2026-11-24.
//
// Auth: the Merchant API token the portal generates, as `Authorization: Bearer`. Pricing:
// SideUp's price list as our rate card ([SideUpRateCard]), one quote per courier.
//
// Address: every order needs SideUp's `area_id`. Our governorate maps to SideUp's city, and the
// town the shopper typed is matched to that city's areas (GET /city/{id}/areas, Arabic, cached a
// day); unmatched, the area named after the governorate stands in, else the booking is refused
// rather than sent to a guessed area.
//
// Fragile: no flag, so the fragile note leads `item_description` and is the `order_notes`.
// Declared value / insurance: no per-order field in the guide, so nothing is sent.
//
// Live, unlike the guide: create answers `data.order_id` with no tracking code (the shipment code
// stands in as ours); the order list carries the status in words ("To Be Picked"), read as the
// guide's snake_case code. Booking with no courier on a new account is refused ("zone not
// Found"), so name one (default_courier).
//
// TODO(sideup): the guide documents no webhooks: poll SideUp parcels with Track; pushes are refused.
// TODO(sideup): no single-order read: Track searches the order list by keyword (shipment code) and
// picks ours by id; a cancelled order drops out of that list, so tracking one is refused.
type sideUpProvider struct{ BaseProvider }

func (s *sideUpProvider) StatusMap() map[string]TrackingStatus { return sideUpStatusMap }

func (s *sideUpProvider) BooksReturnPickups() bool { return true }

// Quote is one quote per courier from the price list.
func (s *sideUpProvider) Quote(_ context.Context, parcel Parcel) ([]Quote, error) {
	card, ok := s.RateCard()
	if !ok {
		return nil, NewNotImplemented(SideUp, "quote")
	}
	return (&SideUpRateCard{Card: card}).Quotes(parcel), nil
}

func (s *sideUpProvider) send(ctx context.Context, operation, method, path string, body map[string]any) (*Response, error) {
	target, err := s.URL(path)
	if err != nil {
		return nil, err
	}
	token, err := s.Setting("api_token")
	if err != nil {
		return nil, err
	}
	return s.Send(ctx, Request{Operation: operation, Method: method, URL: target, Header: http.Header{"Authorization": {"Bearer " + token}}, Body: body})
}

func (s *sideUpProvider) CreateShipment(ctx context.Context, request ShipmentRequest) (BookedShipment, error) {
	return s.book(ctx, request, false, "create")
}

// CreateReturnPickup is `reverse_order: 1` on the same create call: the courier collects the
// parcel from the shopper and brings it back.
func (s *sideUpProvider) CreateReturnPickup(ctx context.Context, request ShipmentRequest) (BookedShipment, error) {
	return s.book(ctx, request, true, "create_return")
}

func (s *sideUpProvider) book(ctx context.Context, request ShipmentRequest, returning bool, operation string) (BookedShipment, error) {
	areaID, err := s.areaID(ctx, request)
	if err != nil {
		return BookedShipment{}, err
	}
	if areaID == 0 {
		return BookedShipment{}, NewRefused("sideup " + operation + ": no SideUp area matches the shopper's town in governorate '" + request.Governorate + "'")
	}
	courier := sideUpCouriers[firstNonEmpty(request.Courier, s.Optional("default_courier"))]
	cod := request.CashOnDelivery.Minor
	if returning {
		cod = 0
	}
	var address []string
	for _, part := range []string{request.AddressLine, request.Building, request.Floor, request.Apartment, firstNonEmpty(request.Locality, request.Area)} {
		if part != "" {
			address = append(address, part)
		}
	}
	allowNote := ""
	if request.AllowOpen {
		allowNote = BostaAllowOpenNote
	}
	body := map[string]any{
		"shipment_code":         request.Reference,
		"name":                  request.ReceiverName,
		"phone":                 localPhone(request.ReceiverPhone),
		"address":               strings.Join(address, ", "),
		"area_id":               areaID,
		"courier":               orNil(courier),
		"total_cash_collection": float64(cod) / 100,
		"zero_cash_collection":  cod == 0,
		"item_description":      cut(noted(request.WaybillNote, request.Description, " — "), 255),
		"order_notes":           noted(request.WaybillNote, allowNote, " / "),
	}
	if request.ReceiverSecondPhone != "" {
		body["receiver_extra_phone"] = localPhone(request.ReceiverSecondPhone)
	}
	if request.WeightGrams > 0 {
		body["weight"] = roundTo(float64(request.WeightGrams)/1000, 2)
	}
	if returning {
		body["reverse_order"] = 1
	}

	resp, err := s.send(ctx, operation, http.MethodPost, "order/store", compactEmpty(body))
	if err != nil {
		return BookedShipment{}, err
	}
	// the live API answers `data.order_id` (and no tracking_code until a courier has one); the guide shows `data.id`
	id := resp.Path("data.order_id")
	if id == nil {
		id = resp.Path("data.id")
	}
	if resp.Failed() || !truthy(id) {
		return BookedShipment{}, s.Refused(resp, operation, s.errors(resp))
	}
	tracking := firstNonEmpty(truthyString(resp.Path("data.tracking_code")), truthyString(resp.Path("data.shipment_code")), request.Reference)
	return BookedShipment{ExternalID: str(id), TrackingNumber: tracking}, nil
}

// Label is SideUp's airway bill: an HTML page made to be printed (GET orders/{id}/printSingleBillIframe).
func (s *sideUpProvider) Label(ctx context.Context, _, externalID string) (ShippingLabel, error) {
	id, err := s.orderID(externalID, "label")
	if err != nil {
		return ShippingLabel{}, err
	}
	resp, err := s.send(ctx, "label", http.MethodGet, "orders/"+rawURLEncode(id)+"/printSingleBillIframe", nil)
	if err != nil {
		return ShippingLabel{}, err
	}
	if resp.Failed() || !strings.Contains(strings.ToLower(string(resp.Body)), "<html") {
		return ShippingLabel{}, s.Refused(resp, "label", "")
	}
	return ShippingLabel{Contents: resp.Body, MimeType: "text/html"}, nil
}

func (s *sideUpProvider) Track(ctx context.Context, trackingNumber, externalID string) (TrackingUpdate, error) {
	id, err := s.orderID(externalID, "track")
	if err != nil {
		return TrackingUpdate{}, err
	}
	resp, err := s.send(ctx, "track", http.MethodGet, "order", map[string]any{"keyword": trackingNumber, "per_page": 10})
	if err != nil {
		return TrackingUpdate{}, err
	}
	if resp.Failed() {
		return TrackingUpdate{}, s.Refused(resp, "track", "")
	}
	items, _ := resp.Path("data.items").([]any)
	for _, item := range items {
		order, ok := item.(map[string]any)
		if !ok || str(order["id"]) != id {
			continue
		}
		status := order["status"]
		if status == nil {
			status = order["shipment_status"]
		}
		return TrackingUpdate{TrackingNumber: trackingNumber, CarrierStatus: str(status), Status: s.MapStatus(ctx, sideUpStatusMap, sideUpStatusCode(str(status)), "")}, nil
	}
	return TrackingUpdate{}, NewRefused("sideup track: order " + id + " is not in SideUp's order list")
}

// Cancel works only while the order is to_be_assigned or to_be_picked: once collected, SideUp
// refuses and a reverse order is the way back.
func (s *sideUpProvider) Cancel(ctx context.Context, _, externalID string) error {
	id, err := s.orderID(externalID, "cancel")
	if err != nil {
		return err
	}
	resp, err := s.send(ctx, "cancel", http.MethodPost, "orders/"+rawURLEncode(id)+"/cancelNormalOrder", nil)
	if err != nil {
		return err
	}
	if resp.Failed() {
		return s.Refused(resp, "cancel", s.errors(resp))
	}
	return nil
}

// VerifyWebhook is false: the guide documents no webhooks.
func (s *sideUpProvider) VerifyWebhook(WebhookRequest) bool { return false }

func (s *sideUpProvider) ParseWebhook(context.Context, WebhookRequest) []TrackingUpdate { return nil }

var sideUpSeparators = regexp.MustCompile(`[\s-]+`)

// sideUpStatusCode: "To Be Picked" (the live order list) and "to_be_picked" (the guide) are one code.
func sideUpStatusCode(status string) string {
	return sideUpSeparators.ReplaceAllString(strings.ToLower(strings.TrimSpace(status)), "_")
}

type sideUpArea struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// areaID is SideUp's area for the parcel: the shopper's town (or area) by name among the city's
// areas, else the area named after the governorate. 0 when nothing matches.
func (s *sideUpProvider) areaID(ctx context.Context, request ShipmentRequest) (int, error) {
	cityID, ok := sideUpCityIDs[request.Governorate]
	if !ok {
		return 0, nil
	}
	areas, err := s.areas(ctx, cityID)
	if err != nil {
		return 0, err
	}
	fallback := ""
	if g, ok := ParseGovernorate(request.Governorate); ok {
		fallback = g.Label(Arabic)
	}
	for _, typed := range []string{request.Locality, request.Area, fallback} {
		needle := plainPlaceName(typed)
		if needle == "" {
			continue
		}
		for _, area := range areas {
			if plainPlaceName(area.Name) == needle {
				return area.ID, nil
			}
		}
	}
	return 0, nil
}

// areas is one city's areas (GET /city/{id}/areas, cached a day). A failed or empty answer isn't kept.
func (s *sideUpProvider) areas(ctx context.Context, cityID int) ([]sideUpArea, error) {
	base, err := s.Setting("base_url")
	if err != nil {
		return nil, err
	}
	key := "sideup:areas:" + md5Hex(base+strconv.Itoa(cityID))
	var cached []sideUpArea
	if cacheGetJSON(ctx, s.Cache, key, &cached) {
		return cached, nil
	}
	resp, err := s.send(ctx, "areas", http.MethodGet, "city/"+strconv.Itoa(cityID)+"/areas", nil)
	if err != nil {
		return nil, err
	}
	var areas []sideUpArea
	if resp.Successful() {
		list, _ := resp.Path("data").([]any)
		for _, item := range list {
			m, ok := item.(map[string]any)
			if !ok || m["id"] == nil || m["name"] == nil {
				continue
			}
			id, err := strconv.Atoi(str(m["id"]))
			if err != nil {
				continue
			}
			areas = append(areas, sideUpArea{ID: id, Name: str(m["name"])})
		}
	}
	if len(areas) > 0 {
		cacheSetJSON(ctx, s.Cache, key, areas, lookupTTL)
	}
	return areas, nil
}

func (s *sideUpProvider) orderID(externalID, operation string) (string, error) {
	if externalID == "" {
		return "", NewRefused("sideup " + operation + ": needs the SideUp order id")
	}
	return externalID, nil
}

// errors is SideUp's reason for a refusal: its validation bag flattened, else the `error` /
// `status.message` it puts a refusal in (e.g. 403 agreements_required), else the messages listed
// in `data`; "" leaves it to `message`.
func (s *sideUpProvider) errors(resp *Response) string {
	if bag := resp.Path("errors"); truthy(bag) {
		if _, isList := bag.([]any); isList || isMap(bag) {
			return strings.Join(flattenStrings(bag), " ")
		}
	}
	errorText := resp.Path("error")
	if errorText == nil {
		errorText = resp.Path("status.message")
	}
	if text, ok := errorText.(string); ok && text != "" {
		return text
	}
	// a 400 can carry its reason as a list in `data` ("zone not Found , 3 from area: … to area: …": no route)
	if data, ok := resp.Path("data").([]any); ok && len(data) > 0 {
		parts := make([]string, 0, len(data))
		for _, v := range data {
			text, isString := v.(string)
			if !isString {
				return ""
			}
			parts = append(parts, text)
		}
		return strings.Join(parts, " ")
	}
	return ""
}

func isMap(v any) bool {
	_, ok := v.(map[string]any)
	return ok
}

// flattenStrings is every leaf of a JSON value as text, in document order where it has one.
func flattenStrings(v any) []string {
	switch x := v.(type) {
	case []any:
		var out []string
		for _, item := range x {
			out = append(out, flattenStrings(item)...)
		}
		return out
	case map[string]any:
		keys := sortedKeys(x)
		var out []string
		for _, k := range keys {
			out = append(out, flattenStrings(x[k])...)
		}
		return out
	case nil:
		return nil
	}
	return []string{str(v)}
}

// truthyString is the value as text when it is truthy, else "" (PHP's `$a ?: …`).
func truthyString(v any) string {
	if truthy(v) {
		return str(v)
	}
	return ""
}
