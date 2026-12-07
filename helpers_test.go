package couriers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
)

// loadRateCards reads the made-up contract prices in testdata/rate_cards.json (the PHP package's
// tests/Fixtures/rate_cards.php).
func loadRateCards(t *testing.T) map[string]RateCard {
	t.Helper()
	raw, err := os.ReadFile("testdata/rate_cards.json")
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	cards := map[string]RateCard{}
	for name, card := range all {
		if strings.HasPrefix(name, "_") {
			continue
		}
		var c RateCard
		if err := json.Unmarshal(card, &c); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		cards[name] = c
	}
	return cards
}

// sentRequest is one request a fake carrier API received.
type sentRequest struct {
	Method   string
	Path     string
	RawQuery string
	Header   http.Header
	Body     []byte
}

// JSON is the request body decoded.
func (r sentRequest) JSON(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(r.Body, &out); err != nil {
		t.Fatalf("body of %s %s is not JSON: %v (%s)", r.Method, r.Path, err, r.Body)
	}
	return out
}

// Form is the request body as form fields.
func (r sentRequest) Form(t *testing.T) url.Values {
	t.Helper()
	values, err := url.ParseQuery(string(r.Body))
	if err != nil {
		t.Fatal(err)
	}
	return values
}

type fakeResponse struct {
	status int
	body   string
	header map[string]string
}

// fakeAPI is a carrier API on httptest: routes answer by path (and a stray request fails the test).
type fakeAPI struct {
	t        *testing.T
	server   *httptest.Server
	mu       sync.Mutex
	routes   map[string][]fakeResponse
	requests []sentRequest
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{t: t, routes: map[string][]fakeResponse{}}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

// URL is the fake's base URL with a path prefix ("/api/merchants").
func (f *fakeAPI) URL(prefix string) string { return f.server.URL + prefix }

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.requests = append(f.requests, sentRequest{Method: r.Method, Path: r.URL.Path, RawQuery: r.URL.RawQuery, Header: r.Header.Clone(), Body: body})
	responses, ok := f.routes[r.URL.Path]
	var resp fakeResponse
	if ok && len(responses) > 0 {
		resp = responses[0]
		if len(responses) > 1 {
			f.routes[r.URL.Path] = responses[1:]
		}
	}
	f.mu.Unlock()
	if !ok {
		f.t.Errorf("stray request: %s %s", r.Method, r.URL.String())
		w.WriteHeader(http.StatusTeapot)
		return
	}
	contentType := "application/json"
	for k, v := range resp.header {
		if strings.EqualFold(k, "Content-Type") {
			contentType = v
		} else {
			w.Header().Set(k, v)
		}
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(resp.status)
	_, _ = io.WriteString(w, resp.body)
}

// on answers a path with a status and a body (a string as is, anything else as JSON); several
// calls queue answers in order, the last one repeating.
func (f *fakeAPI) on(path string, status int, body any, header ...map[string]string) {
	f.t.Helper()
	text, isString := body.(string)
	if !isString {
		raw, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		text = string(raw)
	}
	resp := fakeResponse{status: status, body: text}
	if len(header) > 0 {
		resp.header = header[0]
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes[path] = append(f.routes[path], resp)
}

// sent is every request whose path ends with the suffix.
func (f *fakeAPI) sent(suffix string) []sentRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []sentRequest
	for _, r := range f.requests {
		if strings.HasSuffix(r.Path, suffix) {
			out = append(out, r)
		}
	}
	return out
}

// only is the single request sent to a path suffix.
func (f *fakeAPI) only(suffix string) sentRequest {
	f.t.Helper()
	got := f.sent(suffix)
	if len(got) != 1 {
		f.t.Fatalf("expected one request to %s, got %d", suffix, len(got))
	}
	return got[0]
}

// roundTripFunc fakes the network at the transport level (no server at all).
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

// callRecorder is a CallLogger that keeps every call.
type callRecorder struct {
	mu    sync.Mutex
	calls []CarrierCall
}

func (c *callRecorder) LogCall(_ context.Context, call CarrierCall) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, call)
}

func urlEncode(s string) string { return url.QueryEscape(s) }

func mustCarrier(t *testing.T, c *Client, name CarrierID) Provider {
	t.Helper()
	p, err := c.Carrier(name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func carrierErr(t *testing.T, err error) *CarrierError {
	t.Helper()
	if err == nil {
		t.Fatal("expected a CarrierError, got nil")
	}
	ce, ok := AsCarrierError(err)
	if !ok {
		t.Fatalf("expected a CarrierError, got %T: %v", err, err)
	}
	return ce
}

func equal[T comparable](t *testing.T, got, want T, what string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}
