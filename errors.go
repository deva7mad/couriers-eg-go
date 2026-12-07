package couriers

import (
	"errors"
	"fmt"
	"strings"
)

// ErrorCode says what kind of failure a [CarrierError] is. It is the translation key of its label.
type ErrorCode string

// The failure codes.
const (
	// CodeUnavailable: the carrier is down, timed out, rate-limited us or answered 5xx. Transient.
	CodeUnavailable ErrorCode = "carrier_unavailable"
	// CodeRefused: the carrier refused the request (a 4xx, a bad address, bad credentials).
	CodeRefused ErrorCode = "carrier_refused"
	// CodeNotImplemented: the adapter can't do this (the carrier's docs don't cover it).
	CodeNotImplemented ErrorCode = "carrier_not_implemented"
	// CodeNotConfigured: a setting the call needs is missing for the environment in use.
	CodeNotConfigured ErrorCode = "carrier_not_configured"
	// CodeByHand: the carrier is booked by hand; there is no API to call.
	CodeByHand ErrorCode = "carrier_by_hand"
	// CodeNoCarrierAvailable: the router found nobody to take the parcel ([NoCarrierAvailableError]).
	CodeNoCarrierAvailable ErrorCode = "no_carrier_available"
	// CodeCarrierError: any other carrier failure.
	CodeCarrierError ErrorCode = "carrier_error"
)

// CarrierError is a carrier call that didn't work: the only error type every [Provider]
// operation returns (besides the context's own error when the caller cancels).
//
// Transient says whether trying again could help (the carrier is down, timed out, rate-limited
// us) or not (it refused the request: bad address, bad credentials, an adapter TODO). Retry only
// the transient ones.
//
// Message is for logs and an admin, never the end customer: it is the carrier's own words or a
// code, and never carries credentials or the receiver's details. [CarrierError.Label] is the
// admin-ready message in English or Arabic.
type CarrierError struct {
	Code      ErrorCode
	Transient bool
	Message   string
}

// Error is the message.
func (e *CarrierError) Error() string { return e.Message }

// Label is the failure in words, for an admin.
func (e *CarrierError) Label(locale Locale) string {
	return Translate(locale, "errors."+string(e.Code))
}

// NewUnavailable is a transient failure: the carrier didn't answer properly; retrying can help.
func NewUnavailable(message string) *CarrierError {
	return &CarrierError{Code: CodeUnavailable, Transient: true, Message: message}
}

// NewRefused is a refusal: trying again won't help.
func NewRefused(message string) *CarrierError {
	return &CarrierError{Code: CodeRefused, Message: message}
}

// NewNotImplemented says the adapter can't do this yet: the carrier's docs don't cover it.
func NewNotImplemented(carrier CarrierID, what string) *CarrierError {
	return &CarrierError{Code: CodeNotImplemented, Message: fmt.Sprintf("%s: %s is not implemented (see the adapter's TODO)", carrier, what)}
}

// NewNotConfigured says the carrier's credentials are missing for the environment in use.
func NewNotConfigured(carrier CarrierID) *CarrierError {
	return &CarrierError{Code: CodeNotConfigured, Message: fmt.Sprintf("%s: credentials are not configured for this environment", carrier)}
}

// NewByHand says the carrier is booked by hand, so the operation has no API to call.
func NewByHand(carrier CarrierID, what string) *CarrierError {
	return &CarrierError{Code: CodeByHand, Message: fmt.Sprintf("%s: %s is done by hand (no API access)", carrier, what)}
}

// AsCarrierError finds the *CarrierError in an error chain.
func AsCarrierError(err error) (*CarrierError, bool) {
	var ce *CarrierError
	if errors.As(err, &ce) {
		return ce, true
	}
	return nil, false
}

// ErrUnknownCarrier is returned (wrapped) by [Client.Carrier] for a name it can't build.
var ErrUnknownCarrier = errors.New("couriers: unknown carrier")

// Failure is one carrier that failed while the router booked: its candidate key and why.
type Failure struct {
	Key string
	Err *CarrierError
}

// NoCarrierAvailableError is the router finding nobody to take the parcel: every candidate was
// ruled out or failed. It wraps a [*CarrierError] (code no_carrier_available) that is transient
// when at least one carrier only failed transiently, so a queued job can retry later.
type NoCarrierAvailableError struct {
	*CarrierError
	// Candidates are every candidate considered, with Skipped set on the ruled-out ones.
	Candidates []Candidate
	// Failures are the carriers that failed to book, in the order tried.
	Failures []Failure
}

func newNoCarrierAvailable(candidates []Candidate, failures []Failure) *NoCarrierAvailableError {
	reasons := make([]string, 0, len(candidates))
	transient := false
	for _, f := range failures {
		transient = transient || f.Err.Transient
	}
	for _, c := range candidates {
		reason := c.Skipped
		if reason == "" {
			reason = "not tried"
			for _, f := range failures {
				if f.Key == c.Key() {
					reason = f.Err.Message
				}
			}
		}
		reasons = append(reasons, c.Key()+": "+reason)
	}
	return &NoCarrierAvailableError{
		CarrierError: &CarrierError{Code: CodeNoCarrierAvailable, Transient: transient, Message: "No carrier could take the parcel. " + strings.Join(reasons, "; ")},
		Candidates:   candidates,
		Failures:     failures,
	}
}

// Error is the message, listing each candidate's reason.
func (e *NoCarrierAvailableError) Error() string { return e.CarrierError.Message }

// Unwrap lets errors.As find the embedded *CarrierError.
func (e *NoCarrierAvailableError) Unwrap() error { return e.CarrierError }
