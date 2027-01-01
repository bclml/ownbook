//go:build attacktest

package channel

import "net/http"

// TryWith makes channels ask each other, and the payment provider, through a
// test's own servers. It is never in a real build.
func TryWith(client *http.Client, stripe string) { outward, stripeAPI = client, stripe }
