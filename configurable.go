package couriers

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strings"
)

// ConfigAuth is how a config-only carrier authenticates ("auth"): Type none, bearer (Token),
// header (Name, Value), basic (Username, Password) or query (Param, Value).
type ConfigAuth struct {
	Type     string `json:"type,omitempty"`
	Token    string `json:"token,omitempty"`
	Name     string `json:"name,omitempty"`
	Value    string `json:"value,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Param    string `json:"param,omitempty"`
}

// ConfigEndpoint is one operation of a config-only carrier ("endpoints.create", "label",
// "track", "cancel", "return_pickup"). Path and Body are templates ([FillTemplate]); the other
// strings are dot paths into the JSON answer.
type ConfigEndpoint struct {
	Method string         `json:"method,omitempty"`
	Path   string         `json:"path"`
	Body   map[string]any `json:"body,omitempty"`
	// Query is used when Body is empty (for a GET).
	Query map[string]any `json:"query,omitempty"`
	// Format is "json" (default) or "form".
	Format string `json:"format,omitempty"`
	// Error is where a 4xx answer's reason is.
	Error string `json:"error,omitempty"`
	// Success is a field that must be truthy for the call to count as accepted.
	Success string `json:"success,omitempty"`

	TrackingNumber string `json:"tracking_number,omitempty"`
	ExternalID     string `json:"external_id,omitempty"`
	LabelURL       string `json:"label_url,omitempty"`

	// Type is the label's form: "pdf" (the body), "url" (URL) or "base64" (Content).
	Type    string `json:"type,omitempty"`
	URL     string `json:"url,omitempty"`
	Content string `json:"content,omitempty"`

	Status     string `json:"status,omitempty"`
	Note       string `json:"note,omitempty"`
	OccurredAt string `json:"occurred_at,omitempty"`
}

// ConfigWebhook is how a config-only carrier pushes ("webhook"). Scheme "secret" (the header
// equals Secret), "hmac_sha256" (hex HMAC of the raw body) or "hmac_sha256_base64". Items names a
// list of events in the body; without it the body is one event. The rest are dot paths into an event.
type ConfigWebhook struct {
	Secret          string         `json:"secret,omitempty"`
	Header          string         `json:"header,omitempty"`
	Scheme          string         `json:"scheme,omitempty"`
	Items           string         `json:"items,omitempty"`
	TrackingNumber  string         `json:"tracking_number,omitempty"`
	Status          string         `json:"status,omitempty"`
	EventID         string         `json:"event_id,omitempty"`
	Note            string         `json:"note,omitempty"`
	OccurredAt      string         `json:"occurred_at,omitempty"`
	Acknowledgement map[string]any `json:"acknowledgement,omitempty"`
}

// configurableProvider is a courier described entirely in configuration (Driver "config"): its
// auth, one endpoint per operation, its status words and its webhook. For the small local
// couriers whose API is a handful of JSON endpoints. Calls go through CarrierHTTP like every
// adapter; an operation without an endpoint fails with CodeNotImplemented.
type configurableProvider struct {
	BaseProvider
	auth      ConfigAuth
	endpoints map[string]ConfigEndpoint
	statuses  map[string]TrackingStatus
	webhook   ConfigWebhook
}

func newConfigurableProvider(base BaseProvider) *configurableProvider {
	p := &configurableProvider{BaseProvider: base, endpoints: map[string]ConfigEndpoint{}, statuses: map[string]TrackingStatus{}}
	base.Settings.Decode("auth", &p.auth)
	base.Settings.Decode("endpoints", &p.endpoints)
	base.Settings.Decode("webhook", &p.webhook)
	var words map[string]string
	base.Settings.Decode("statuses", &words)
	for theirs, ours := range words {
		if status, ok := ParseTrackingStatus(ours); ok {
			p.statuses[strings.ToLower(theirs)] = status
		}
	}
	return p
}

func (p *configurableProvider) CreateShipment(ctx context.Context, request ShipmentRequest) (BookedShipment, error) {
	return p.book(ctx, "create", request)
}

func (p *configurableProvider) CreateReturnPickup(ctx context.Context, request ShipmentRequest) (BookedShipment, error) {
	return p.book(ctx, "return_pickup", request)
}

func (p *configurableProvider) Label(ctx context.Context, trackingNumber, externalID string) (ShippingLabel, error) {
	endpoint, err := p.endpoint("label")
	if err != nil {
		return ShippingLabel{}, err
	}
	resp, err := p.call(ctx, "label", endpoint, p.context(nil, trackingNumber, externalID))
	if err != nil {
		return ShippingLabel{}, err
	}
	switch endpoint.Type {
	case "url":
		link, err := p.read(resp, endpoint.URL, "url", "label")
		if err != nil {
			return ShippingLabel{}, err
		}
		return ShippingLabel{MimeType: "application/pdf", URL: str(link)}, nil
	case "base64":
		content, err := p.read(resp, endpoint.Content, "content", "label")
		if err != nil {
			return ShippingLabel{}, err
		}
		decoded, decodeErr := base64.StdEncoding.Strict().DecodeString(str(content))
		if decodeErr != nil || len(decoded) == 0 {
			return ShippingLabel{}, NewRefused(string(p.Name) + " label: not base64")
		}
		return ShippingLabel{Contents: decoded, MimeType: "application/pdf"}, nil
	}
	mimeType := resp.Header.Get("Content-Type")
	if mimeType == "" {
		mimeType = "application/pdf"
	}
	return ShippingLabel{Contents: resp.Body, MimeType: mimeType}, nil
}

func (p *configurableProvider) Track(ctx context.Context, trackingNumber, externalID string) (TrackingUpdate, error) {
	endpoint, err := p.endpoint("track")
	if err != nil {
		return TrackingUpdate{}, err
	}
	resp, err := p.call(ctx, "track", endpoint, p.context(nil, trackingNumber, externalID))
	if err != nil {
		return TrackingUpdate{}, err
	}
	code, err := p.read(resp, endpoint.Status, "status", "track")
	if err != nil {
		return TrackingUpdate{}, err
	}
	note := ""
	if endpoint.Note != "" {
		note = str(resp.Path(endpoint.Note))
	}
	var at any
	if endpoint.OccurredAt != "" {
		at = resp.Path(endpoint.OccurredAt)
	}
	return TrackingUpdate{
		TrackingNumber: trackingNumber, CarrierStatus: str(code), Status: p.mapStatus(ctx, str(code), note),
		OccurredAt: parseTime(at, p.Location), Note: note,
	}, nil
}

func (p *configurableProvider) Cancel(ctx context.Context, trackingNumber, externalID string) error {
	endpoint, err := p.endpoint("cancel")
	if err != nil {
		return err
	}
	_, err = p.call(ctx, "cancel", endpoint, p.context(nil, trackingNumber, externalID))
	return err
}

// VerifyWebhook checks the configured scheme; no webhook config (or no secret) refuses every push.
func (p *configurableProvider) VerifyWebhook(request WebhookRequest) bool {
	header := p.webhook.Header
	if header == "" {
		header = "X-Webhook-Secret"
	}
	given := request.HeaderValue(header)
	if p.webhook.Secret == "" || given == "" {
		return false
	}
	expected := p.webhook.Secret
	switch p.webhook.Scheme {
	case "hmac_sha256":
		mac := hmac.New(sha256.New, []byte(p.webhook.Secret))
		mac.Write(request.Body)
		expected = hex.EncodeToString(mac.Sum(nil))
	case "hmac_sha256_base64":
		mac := hmac.New(sha256.New, []byte(p.webhook.Secret))
		mac.Write(request.Body)
		expected = base64.StdEncoding.EncodeToString(mac.Sum(nil))
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(given)) == 1
}

// ParseWebhook reads one event, or the list Items names.
func (p *configurableProvider) ParseWebhook(ctx context.Context, request WebhookRequest) []TrackingUpdate {
	body := request.Payload()
	events := []any{body}
	if p.webhook.Items != "" {
		list, _ := dig(body, p.webhook.Items).([]any)
		events = list
	}
	path := func(configured, fallback string) string {
		if configured != "" {
			return configured
		}
		return fallback
	}
	var updates []TrackingUpdate
	for _, event := range events {
		tracking := str(dig(event, path(p.webhook.TrackingNumber, "tracking_number")))
		code := str(dig(event, path(p.webhook.Status, "status")))
		if tracking == "" || code == "" {
			continue
		}
		note := ""
		if p.webhook.Note != "" {
			note = str(dig(event, p.webhook.Note))
		}
		var at, id any
		if p.webhook.OccurredAt != "" {
			at = dig(event, p.webhook.OccurredAt)
		}
		if p.webhook.EventID != "" {
			id = dig(event, p.webhook.EventID)
		}
		key := str(id)
		if id == nil || key == "" {
			atText := ""
			if isScalar(at) {
				atText = str(at)
			}
			key = strings.Join([]string{tracking, code, atText}, ":")
		}
		updates = append(updates, TrackingUpdate{
			TrackingNumber: tracking, CarrierStatus: code, Status: p.mapStatus(ctx, code, note),
			OccurredAt: parseTime(at, p.Location), EventKey: key, Note: note,
		})
	}
	return updates
}

func (p *configurableProvider) WebhookAcknowledgement() map[string]any {
	return p.webhook.Acknowledgement
}

// StatusMap is empty: config-only carriers map their words per instance, case-insensitively.
func (p *configurableProvider) StatusMap() map[string]TrackingStatus {
	return map[string]TrackingStatus{}
}

// mapStatus matches the carrier's word case-insensitively against its "statuses".
func (p *configurableProvider) mapStatus(ctx context.Context, code, note string) TrackingStatus {
	return p.Statuses.Map(ctx, p.Name, strings.ToLower(code), p.statuses, note)
}

func (p *configurableProvider) book(ctx context.Context, operation string, request ShipmentRequest) (BookedShipment, error) {
	endpoint, err := p.endpoint(operation)
	if err != nil {
		return BookedShipment{}, err
	}
	resp, err := p.call(ctx, operation, endpoint, p.context(shipmentContext(request), "", ""))
	if err != nil {
		return BookedShipment{}, err
	}
	tracking, err := p.read(resp, endpoint.TrackingNumber, "tracking_number", operation)
	if err != nil {
		return BookedShipment{}, err
	}
	booked := BookedShipment{TrackingNumber: str(tracking)}
	if endpoint.ExternalID != "" {
		booked.ExternalID = str(resp.Path(endpoint.ExternalID))
	}
	if endpoint.LabelURL != "" && truthy(resp.Path(endpoint.LabelURL)) {
		booked.LabelURL = str(resp.Path(endpoint.LabelURL))
	}
	return booked, nil
}

func (p *configurableProvider) endpoint(operation string) (ConfigEndpoint, error) {
	endpoint, ok := p.endpoints[operation]
	if !ok || endpoint.Path == "" {
		return ConfigEndpoint{}, NewNotImplemented(p.Name, operation)
	}
	return endpoint, nil
}

func (p *configurableProvider) call(ctx context.Context, operation string, endpoint ConfigEndpoint, values map[string]any) (*Response, error) {
	base := p.Optional("base_url")
	if base == "" {
		return nil, NewNotConfigured(p.Name)
	}
	method := strings.ToUpper(endpoint.Method)
	if method == "" {
		method = http.MethodGet
	}
	target := strings.TrimRight(base, "/") + "/" + strings.TrimLeft(TemplatePath(endpoint.Path, values), "/")
	template := endpoint.Body
	if template == nil {
		template = endpoint.Query
	}
	req := Request{Operation: operation, Method: method, URL: target, Header: http.Header{}, Body: FillTemplate(template, values), Form: endpoint.Format == "form"}
	if err := p.authenticate(&req); err != nil {
		return nil, err
	}
	resp, err := p.Send(ctx, req)
	if err != nil {
		return nil, err
	}
	if resp.ClientError() {
		message := ""
		if endpoint.Error != "" {
			message = str(resp.Path(endpoint.Error))
		} else if v := resp.Path("message"); v != nil {
			message = str(v)
		} else if v := resp.Path("error"); v != nil {
			message = str(v)
		} else {
			message = "HTTP " + jsonInt(int64(resp.StatusCode))
		}
		return nil, NewRefused(string(p.Name) + " " + operation + ": " + cut(message, 300))
	}
	if endpoint.Success != "" && !truthy(resp.Path(endpoint.Success)) {
		message := "refused"
		if v := resp.Path("message"); v != nil {
			message = str(v)
		}
		return nil, NewRefused(string(p.Name) + " " + operation + ": " + cut(message, 300))
	}
	return resp, nil
}

func (p *configurableProvider) authenticate(req *Request) error {
	need := func(value string) (string, error) {
		if value == "" {
			return "", NewNotConfigured(p.Name)
		}
		return value, nil
	}
	switch p.auth.Type {
	case "bearer":
		token, err := need(p.auth.Token)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	case "header":
		name, err := need(p.auth.Name)
		if err != nil {
			return err
		}
		value, err := need(p.auth.Value)
		if err != nil {
			return err
		}
		req.Header.Set(name, value)
	case "basic":
		user, err := need(p.auth.Username)
		if err != nil {
			return err
		}
		pass, err := need(p.auth.Password)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+pass)))
	case "query":
		param, err := need(p.auth.Param)
		if err != nil {
			return err
		}
		value, err := need(p.auth.Value)
		if err != nil {
			return err
		}
		separator := "?"
		if strings.Contains(req.URL, "?") {
			separator = "&"
		}
		req.URL += separator + rawURLEncode(param) + "=" + rawURLEncode(value)
	}
	return nil
}

// read is a required value of the answer; missing or empty is a refusal.
func (p *configurableProvider) read(resp *Response, path, key, operation string) (any, error) {
	var value any
	if path != "" {
		value = resp.Path(path)
	}
	if value == nil || value == "" {
		return nil, NewRefused(string(p.Name) + " " + operation + ": no `" + key + "` in the answer")
	}
	return value, nil
}

// context is the template values: the booking's fields, the tracking number and external id,
// "sender" and the plain settings (without auth, webhook, endpoints, statuses, rate_card).
func (p *configurableProvider) context(values map[string]any, trackingNumber, externalID string) map[string]any {
	if values == nil {
		values = map[string]any{"trackingNumber": trackingNumber, "externalId": orNil(externalID)}
	}
	sender := p.Settings.generic("sender")
	if sender == nil {
		sender = map[string]any{}
	}
	values["sender"] = sender
	settings := map[string]any{}
	for key := range p.Settings {
		switch key {
		case "auth", "webhook", "endpoints", "statuses", "rate_card":
			continue
		}
		settings[key] = p.Settings.generic(key)
	}
	values["settings"] = settings
	return values
}
