// Package couriers puts the couriers that deliver in Egypt behind one interface: book, label,
// track and cancel parcels with Bosta, J&T Express, SideUp and Fincart, let a router pick the
// cheapest carrier that can take a parcel, and add any other courier from configuration alone.
//
// It is the Go port of the PHP package deva7mad/laravel-couriers-eg and behaves the same way:
//
//   - Every carrier implements [Provider]. Every operation fails only with a [*CarrierError]
//     (or the context's own error when the caller cancels), whose Transient field says whether
//     retrying can help.
//   - Every carrier status maps through an explicit table onto one [TrackingStatus]. Codes the
//     carrier's docs don't list become [StatusUnknown]; they are never guessed, and the
//     [StatusLearner] remembers them with a suggested mapping.
//   - Money is always an integer amount in minor units ([Money]), never a float.
//   - Production APIs are called only when [Config.Production] is true; every call is logged
//     through a [CallLogger] with credentials and personal details redacted.
//
// Start with [New], then [Client.Carrier] or [Client.Router].
package couriers
