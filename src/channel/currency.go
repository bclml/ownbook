package channel

import "slices"

// YourBook keeps every price in hundredths. The payment provider counts in the
// smallest coin there is, and some currencies have none, or a smaller one. See
// https://docs.stripe.com/currencies. UGX and ISK count as having hundredths.
var (
	noCoins    = []string{"bif", "clp", "djf", "gnf", "jpy", "kmf", "krw", "mga", "pyg", "rwf", "vnd", "vuv", "xaf", "xof", "xpf"}
	thousandth = []string{"bhd", "jod", "kwd", "omr", "tnd"}
)

// toProvider turns hundredths into what the provider counts in.
func toProvider(hundredths int64, currency string) int64 {
	switch {
	case slices.Contains(noCoins, currency):
		return (hundredths + 50) / 100
	case slices.Contains(thousandth, currency):
		return hundredths * 10
	}
	return hundredths
}

// fromProvider is the way back.
func fromProvider(amount int64, currency string) int64 {
	switch {
	case slices.Contains(noCoins, currency):
		return amount * 100
	case slices.Contains(thousandth, currency):
		return amount / 10
	}
	return amount
}
