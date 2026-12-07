package couriers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// CarrierCall is one HTTP call to a carrier, as [CarrierHTTP] saw it. Request and Response are
// already scrubbed by [Scrub] (no credentials, no receiver details), so the whole thing is safe
// to store.
type CarrierCall struct {
	Carrier    CarrierID `json:"carrier"`
	Operation  string    `json:"operation"`
	Method     string    `json:"method"`
	URL        string    `json:"url"`
	Request    any       `json:"request"`
	StatusCode int       `json:"status_code"`
	Response   any       `json:"response"`
	// Error is the connection error when the carrier never answered.
	Error      string `json:"error,omitempty"`
	DurationMs int64  `json:"duration_ms"`
	// Reference is what [WithReference] tied the call to (your shipment id, say).
	Reference any `json:"reference,omitempty"`
}

// Failed reports whether the carrier never answered or answered 4xx/5xx.
func (c CarrierCall) Failed() bool {
	return c.Error != "" || c.StatusCode == 0 || c.StatusCode >= 400
}

// CallLogger is where every carrier call is recorded. The package ships [NopLogger] (the default)
// and [SlogLogger]; write your own to keep calls in a table next to your shipments.
type CallLogger interface {
	LogCall(ctx context.Context, call CarrierCall)
}

// CallLoggerFunc adapts a function to [CallLogger].
type CallLoggerFunc func(ctx context.Context, call CarrierCall)

// LogCall calls f.
func (f CallLoggerFunc) LogCall(ctx context.Context, call CarrierCall) { f(ctx, call) }

// NopLogger records nothing.
type NopLogger struct{}

// LogCall does nothing.
func (NopLogger) LogCall(context.Context, CarrierCall) {}

// SlogLogger writes each call to a log/slog logger: a warning when the carrier failed, else an info line.
type SlogLogger struct{ Logger *slog.Logger }

// LogCall writes the call.
func (l SlogLogger) LogCall(ctx context.Context, call CarrierCall) {
	logger := l.Logger
	if logger == nil {
		logger = slog.Default()
	}
	level := slog.LevelInfo
	if call.Failed() {
		level = slog.LevelWarn
	}
	logger.Log(ctx, level, string(call.Carrier)+" "+call.Operation,
		"carrier", call.Carrier, "operation", call.Operation, "method", call.Method, "url", call.URL,
		"request", call.Request, "status_code", call.StatusCode, "response", call.Response,
		"error", call.Error, "duration_ms", call.DurationMs, "reference", call.Reference)
}

type referenceKey struct{}

// WithReference ties every carrier call made with the returned context to your record (a
// shipment id): each [CarrierCall] logged during it carries the reference.
func WithReference(ctx context.Context, reference any) context.Context {
	return context.WithValue(ctx, referenceKey{}, reference)
}

// ReferenceFrom is the reference [WithReference] put on the context, if any.
func ReferenceFrom(ctx context.Context) any { return ctx.Value(referenceKey{}) }

// Request is one call an adapter makes through [CarrierHTTP].
type Request struct {
	// Operation names the call in the log ("create", "track", "areas").
	Operation string
	Method    string
	URL       string
	Header    http.Header
	// Body is sent as the query string of a GET, else as JSON (or a form when Form is set). Nil
	// or empty sends no body.
	Body map[string]any
	// Form sends Body form-encoded instead of JSON.
	Form bool
	// LogBody is what to log instead of Body (J&T's body is a JSON string inside a form).
	LogBody any
}

// Response is a carrier's answer, for the adapter to read.
type Response struct {
	StatusCode int
	Header     http.Header
	Body       []byte

	decoded any
	parsed  bool
}

// JSON is the body decoded (numbers as json.Number), or nil when it isn't JSON.
func (r *Response) JSON() any {
	if !r.parsed {
		r.decoded, _ = decodeJSON(r.Body)
		r.parsed = true
	}
	return r.decoded
}

// Path reads a dot path ("data.trackingNumber") from the JSON body; nil when missing.
func (r *Response) Path(path string) any { return dig(r.JSON(), path) }

// String reads a dot path as text (PHP's (string) cast: nil is "", numbers keep their digits).
func (r *Response) String(path string) string { return str(r.Path(path)) }

// Failed reports a 4xx or 5xx answer.
func (r *Response) Failed() bool { return r.StatusCode >= 400 }

// Successful reports a 2xx answer.
func (r *Response) Successful() bool { return r.StatusCode >= 200 && r.StatusCode < 300 }

// ClientError reports a 4xx answer.
func (r *Response) ClientError() bool { return r.StatusCode >= 400 && r.StatusCode < 500 }

// CarrierHTTP is the one way adapters reach a carrier: a timeout, and a [CallLogger] entry for
// every call (scrubbed by [Scrub]). A carrier that is down, times out, rate-limits us (429) or
// answers 5xx becomes a transient [*CarrierError], worth retrying; a SOAP Client fault (HTTP 500)
// is a refusal; anything else comes back as the [*Response] for the adapter to read (a 4xx is the
// adapter's to turn into a refusal).
//
// It holds no per-request state, so one value serves concurrent calls.
type CarrierHTTP struct {
	client  *http.Client
	logger  CallLogger
	timeout time.Duration
}

// NewCarrierHTTP builds the HTTP layer: client nil means http.DefaultClient, logger nil means
// [NopLogger], timeout 0 means 20 seconds.
func NewCarrierHTTP(client *http.Client, logger CallLogger, timeout time.Duration) *CarrierHTTP {
	if client == nil {
		client = http.DefaultClient
	}
	if logger == nil {
		logger = NopLogger{}
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	return &CarrierHTTP{client: client, logger: logger, timeout: timeout}
}

var soapClientFault = regexp.MustCompile(`(?s)<(?:\w+:)?faultcode>(?:\w+:)?Client</(?:\w+:)?faultcode>.*?<(?:\w+:)?faultstring[^>]*>(.*?)</`)

// Send makes the call for a carrier and logs it. It fails with a transient *CarrierError when the
// carrier is unreachable, times out, or answers 429/5xx; with a refusal on a SOAP Client fault;
// and with ctx.Err() when the caller's context ends first.
func (h *CarrierHTTP) Send(ctx context.Context, carrier CarrierID, req Request) (*Response, error) {
	method := strings.ToUpper(req.Method)
	if method == "" {
		method = http.MethodGet
	}
	started := time.Now()
	loggedURL := cut(req.URL, 500)
	var logged any
	if req.LogBody != nil {
		logged = Scrub(req.LogBody)
	} else if len(req.Body) > 0 {
		logged = Scrub(req.Body)
	}
	if m, ok := logged.(map[string]any); ok && len(m) == 0 {
		logged = nil
	}

	httpReq, err := h.build(ctx, method, req)
	if err != nil {
		return nil, NewRefused(fmt.Sprintf("%s %s: %v", carrier, req.Operation, err))
	}
	callCtx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	httpReq = httpReq.WithContext(callCtx)

	resp, err := h.client.Do(httpReq)
	var body []byte
	if err == nil {
		body, err = io.ReadAll(resp.Body)
		resp.Body.Close()
	}
	call := CarrierCall{
		Carrier: carrier, Operation: req.Operation, Method: method, URL: loggedURL, Request: logged,
		DurationMs: time.Since(started).Milliseconds(), Reference: ReferenceFrom(ctx),
	}
	if err != nil {
		call.Error = cut(err.Error(), 500)
		h.logger.LogCall(ctx, call)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, NewUnavailable(fmt.Sprintf("%s %s: %s", carrier, req.Operation, connectionMessage(err)))
	}

	response := &Response{StatusCode: resp.StatusCode, Header: resp.Header, Body: body}
	call.StatusCode = response.StatusCode
	call.Response = responseForLog(response)
	h.logger.LogCall(ctx, call)

	// SOAP services answer every fault with HTTP 500; a Client fault is our request, not an outage
	if response.StatusCode >= 500 {
		if m := soapClientFault.FindSubmatch(body); m != nil {
			return nil, NewRefused(fmt.Sprintf("%s %s: %s", carrier, req.Operation, cut(html.UnescapeString(string(m[1])), 300)))
		}
	}
	if response.StatusCode >= 500 || response.StatusCode == http.StatusTooManyRequests {
		return nil, NewUnavailable(fmt.Sprintf("%s %s: HTTP %d", carrier, req.Operation, response.StatusCode))
	}
	return response, nil
}

func (h *CarrierHTTP) build(ctx context.Context, method string, req Request) (*http.Request, error) {
	target, err := url.Parse(req.URL)
	if err != nil {
		return nil, err
	}
	var body io.Reader
	contentType := ""
	if len(req.Body) > 0 {
		if method == http.MethodGet {
			query := target.Query()
			for key, values := range formValues(req.Body) {
				for _, v := range values {
					query.Add(key, v)
				}
			}
			target.RawQuery = query.Encode()
		} else if req.Form {
			body = strings.NewReader(encodeForm(req.Body))
			contentType = "application/x-www-form-urlencoded"
		} else {
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			enc.SetEscapeHTML(false)
			if err := enc.Encode(req.Body); err != nil {
				return nil, err
			}
			body = bytes.NewReader(bytes.TrimRight(buf.Bytes(), "\n"))
			contentType = "application/json"
		}
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "application/json")
	if contentType != "" {
		httpReq.Header.Set("Content-Type", contentType)
	}
	for key, values := range req.Header {
		for i, v := range values {
			if i == 0 {
				httpReq.Header.Set(key, v)
			} else {
				httpReq.Header.Add(key, v)
			}
		}
	}
	return httpReq, nil
}

func connectionMessage(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Timeout() {
		return "timed out: " + urlErr.Err.Error()
	}
	return err.Error()
}

func responseForLog(r *Response) any {
	switch decoded := r.JSON().(type) {
	case map[string]any, []any:
		return Scrub(decoded)
	}
	if len(r.Body) == 0 {
		return nil
	}
	return map[string]any{"body": Scrub(string(r.Body))}
}

// formValues flattens a body into form fields the way PHP's http_build_query does (a[b]=c).
func formValues(body map[string]any) url.Values {
	values := url.Values{}
	var add func(prefix string, v any)
	add = func(prefix string, v any) {
		switch x := v.(type) {
		case nil:
		case map[string]any:
			for k, item := range x {
				add(prefix+"["+k+"]", item)
			}
		case []any:
			for i, item := range x {
				add(fmt.Sprintf("%s[%d]", prefix, i), item)
			}
		case []string:
			for i, item := range x {
				add(fmt.Sprintf("%s[%d]", prefix, i), item)
			}
		case bool:
			if x {
				values.Add(prefix, "1")
			} else {
				values.Add(prefix, "0")
			}
		default:
			values.Add(prefix, fmt.Sprint(x))
		}
	}
	for k, v := range body {
		add(k, v)
	}
	return values
}

func encodeForm(body map[string]any) string {
	values := formValues(body)
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		for _, v := range values[k] {
			parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(v))
		}
	}
	return strings.Join(parts, "&")
}
