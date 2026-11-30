package chains

import "time"

// Subscan rejects pages larger than 25 rows on our API plan with
// 403 "row_limit_exceeded" (100 used to work), and rate-limits bursts, so
// Polkadot and Avail page through it in small, spaced-out requests.
const (
	subscanPageSize  = 25
	subscanPageDelay = 300 * time.Millisecond
)
