package couriers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
)

// maxWebhookBody caps what a push may send (1 MiB).
const maxWebhookBody = 1 << 20

// WebhookRequest is an incoming push as the adapters read it, independent of any web framework:
// the method, the headers and the raw body (signatures are computed over the exact bytes).
type WebhookRequest struct {
	Method string
	Header http.Header
	Body   []byte
}

// NewWebhookRequest reads a net/http request (its body up to 1 MiB).
func NewWebhookRequest(r *http.Request) (WebhookRequest, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBody+1))
	if err != nil {
		return WebhookRequest{}, err
	}
	if len(body) > maxWebhookBody {
		return WebhookRequest{}, errors.New("couriers: webhook body too large")
	}
	return WebhookRequest{Method: r.Method, Header: r.Header.Clone(), Body: body}, nil
}

// HeaderValue is one header ("" when absent), matched case-insensitively.
func (w WebhookRequest) HeaderValue(name string) string { return http.Header(w.Header).Get(name) }

func (w WebhookRequest) isForm() bool {
	mediaType, _, _ := mime.ParseMediaType(w.HeaderValue("Content-Type"))
	return mediaType == "application/x-www-form-urlencoded"
}

// Payload is the body decoded: a form's fields, or the JSON document (numbers as json.Number);
// nil when it is neither.
func (w WebhookRequest) Payload() any {
	if w.isForm() {
		values, err := url.ParseQuery(string(w.Body))
		if err != nil {
			return nil
		}
		out := map[string]any{}
		for key, v := range values {
			if len(v) > 0 {
				out[key] = v[len(v)-1]
			}
		}
		return out
	}
	decoded, _ := decodeJSON(bytes.TrimSpace(w.Body))
	return decoded
}

// Input reads one field (a dot path) of the payload, as Laravel's $request->input() does.
func (w WebhookRequest) Input(path string) any { return dig(w.Payload(), path) }

// WebhookEvent is one update a verified push carried. Carriers retry pushes: apply each
// Update.EventKey once.
type WebhookEvent struct {
	Carrier CarrierID
	Update  TrackingUpdate
	// Payload is the push's body, scrubbed by Scrub.
	Payload any
}

// WebhookFunc receives each update of a verified push. An error answers 500 so the carrier
// pushes again later.
type WebhookFunc func(ctx context.Context, event WebhookEvent) error

// HandleWebhook handles one push without any web framework and returns the status and JSON body
// to answer with: 404 for a carrier it doesn't know, 401 when verification fails (nothing is
// parsed), else onUpdate per update and 200 with what the carrier's push protocol expects.
func (c *Client) HandleWebhook(ctx context.Context, carrier CarrierID, request WebhookRequest, onUpdate WebhookFunc) (status int, body []byte) {
	if !c.Supports(carrier) {
		return http.StatusNotFound, jsonMessage("Not Found")
	}
	provider, err := c.Carrier(carrier)
	if err != nil {
		return http.StatusNotFound, jsonMessage("Not Found")
	}
	if !provider.VerifyWebhook(request) {
		return http.StatusUnauthorized, jsonMessage("Unauthorized")
	}
	payload := Scrub(request.Payload())
	for _, update := range provider.ParseWebhook(ctx, request) {
		if onUpdate == nil {
			continue
		}
		if err := onUpdate(ctx, WebhookEvent{Carrier: carrier, Update: update, Payload: payload}); err != nil {
			return http.StatusInternalServerError, jsonMessage("Server Error")
		}
	}
	ack := provider.WebhookAcknowledgement()
	if ack == nil {
		return http.StatusOK, []byte("{}")
	}
	out, err := json.Marshal(ack)
	if err != nil {
		return http.StatusInternalServerError, jsonMessage("Server Error")
	}
	return http.StatusOK, out
}

// WebhookHandler is a net/http handler for carriers' pushes. Mount it on a route with a
// {carrier} wildcard (Go 1.22 patterns); without one, the last path segment names the carrier:
//
//	mux.Handle("POST /webhooks/couriers/{carrier}", client.WebhookHandler(onUpdate))
func (c *Client) WebhookHandler(onUpdate WebhookFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write(jsonMessage("Method Not Allowed"))
			return
		}
		carrier := r.PathValue("carrier")
		if carrier == "" {
			carrier = r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		}
		request, err := NewWebhookRequest(r)
		if err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_, _ = w.Write(jsonMessage("Payload Too Large"))
			return
		}
		status, body := c.HandleWebhook(r.Context(), CarrierID(carrier), request, onUpdate)
		w.WriteHeader(status)
		_, _ = w.Write(body)
	})
}

func jsonMessage(message string) []byte {
	out, _ := json.Marshal(map[string]string{"message": message})
	return out
}
