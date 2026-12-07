// Command statuses lists the carrier status codes nobody mapped yet, with a suggestion and the
// override lines to paste into Config.StatusOverrides — the Go counterpart of the PHP package's
// `php artisan couriers:statuses`.
//
// A real app points Config.Cache at shared storage (Redis, a table) so the codes its web and
// worker processes saw are listed here; this demo maps two codes first so there is something to show.
//
//	go run ./examples/statuses           # list
//	go run ./examples/statuses -forget   # clear what was learned
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	couriers "github.com/deva7mad/couriers-eg-go"
)

func main() {
	carrier := flag.String("carrier", "", "only this carrier")
	forget := flag.Bool("forget", false, "clear what was learned")
	flag.Parse()
	ctx := context.Background()

	client := couriers.New(couriers.Config{
		OnUnknownStatus: func(_ context.Context, s couriers.UnknownStatus) {
			fmt.Fprintf(os.Stderr, "new status from %s: %q (suggested: %s)\n", s.Carrier, s.Code, s.Suggestion)
		},
	})
	// what a webhook or a Track call would have run into
	_, _ = client.MapStatus(ctx, couriers.Bosta, "99", "Returning to shipper after 3 failed attempts")
	_, _ = client.MapStatus(ctx, couriers.Fincart, "processing:lost in hub", "")

	learner := client.Statuses()
	if *forget {
		learner.Forget(ctx, couriers.CarrierID(*carrier))
		fmt.Println("Forgotten.")
		return
	}
	rows := learner.Unknown(ctx, couriers.CarrierID(*carrier))
	if len(rows) == 0 {
		fmt.Println("No unknown carrier statuses seen.")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "CARRIER\tCODE\tSEEN\tLAST SEEN\tCARRIER SAYS\tSUGGESTION")
	for _, r := range rows {
		suggestion := string(r.Suggestion)
		if suggestion == "" {
			suggestion = "?"
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\t%s\n", r.Carrier, r.Code, r.Count, r.LastSeen.Format(time.RFC3339), r.Note, suggestion)
	}
	w.Flush()

	fmt.Println("\nCheck the suggestions, then add to Config.StatusOverrides:")
	fmt.Print(couriers.OverridesSnippet(rows))
}
