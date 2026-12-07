// Command extending shows the extension points the README's "Extending" section is lifted from:
// your own settings source, your own call log, and a carrier written in Go.
//
//	go run ./examples/extending
package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"

	couriers "github.com/deva7mad/couriers-eg-go"
)

// MySettings keeps carriers' credentials in a database table edited from an admin page.
type MySettings struct{ db *sql.DB }

func (s MySettings) For(carrier couriers.CarrierID) couriers.Settings {
	return couriers.Settings{"api_key": os.Getenv("BOSTA_SANDBOX_API_KEY"), "base_url": "https://stg-app.bosta.co/api/v2"} // read from your table
}

func (s MySettings) Environment(carrier couriers.CarrierID) couriers.Environment {
	return couriers.Sandbox
}

func (s MySettings) BooksByHand(carrier couriers.CarrierID) bool { return false }

// AcmeProvider is a carrier written in Go: BaseProvider brings settings, logged HTTP calls,
// error helpers, Quote from the rate card and the rest of the defaults.
type AcmeProvider struct{ couriers.BaseProvider }

func (a *AcmeProvider) CreateShipment(ctx context.Context, r couriers.ShipmentRequest) (couriers.BookedShipment, error) {
	url, err := a.URL("orders")
	if err != nil {
		return couriers.BookedShipment{}, err // not configured
	}
	resp, err := a.Send(ctx, couriers.Request{Operation: "create", Method: "POST", URL: url, Body: map[string]any{"ref": r.Reference}})
	if err != nil {
		return couriers.BookedShipment{}, err // down, timed out or rate-limited: transient
	}
	if resp.Failed() {
		return couriers.BookedShipment{}, a.Refused(resp, "create", "")
	}
	return couriers.BookedShipment{TrackingNumber: resp.String("data.awb")}, nil
}

func (a *AcmeProvider) Label(context.Context, string, string) (couriers.ShippingLabel, error) {
	return couriers.ShippingLabel{}, couriers.NewNotImplemented(a.Name, "getLabel")
}

func (a *AcmeProvider) Track(context.Context, string, string) (couriers.TrackingUpdate, error) {
	return couriers.TrackingUpdate{}, couriers.NewNotImplemented(a.Name, "track")
}

func (a *AcmeProvider) Cancel(context.Context, string, string) error {
	return couriers.NewNotImplemented(a.Name, "cancel")
}

func (a *AcmeProvider) VerifyWebhook(couriers.WebhookRequest) bool { return false }

func (a *AcmeProvider) ParseWebhook(context.Context, couriers.WebhookRequest) []couriers.TrackingUpdate {
	return nil
}

func (a *AcmeProvider) StatusMap() map[string]couriers.TrackingStatus {
	return map[string]couriers.TrackingStatus{"DELIVERED": couriers.StatusDelivered}
}

func main() {
	ctx := context.Background()
	var db *sql.DB // your database
	var shipmentID int64 = 42

	client := couriers.New(couriers.Config{
		Settings: MySettings{db: db},
		Logger: couriers.CallLoggerFunc(func(ctx context.Context, call couriers.CarrierCall) {
			// already scrubbed of secrets and personal data: store it next to your shipments
			fmt.Println(call.Carrier, call.Operation, call.StatusCode, call.Reference)
		}),
	})

	// tie every log entry of one booking to your record
	bosta, _ := client.Carrier(couriers.Bosta)
	if os.Getenv("BOSTA_SANDBOX_API_KEY") != "" {
		_, _ = bosta.Track(couriers.WithReference(ctx, shipmentID), "7234", "")
	}

	client.Extend("acme", func(deps couriers.CarrierDeps) (couriers.Provider, error) {
		return &AcmeProvider{couriers.NewBaseProvider(deps)}, nil
	})
}
