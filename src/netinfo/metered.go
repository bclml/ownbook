package netinfo

import (
	"sync"
	"time"
)

var cost struct {
	sync.Mutex
	asked time.Time
	pays  bool
}

// Metered reports whether the system says that this connection is paid by the
// amount used, such as a phone's. Helping others waits then.
func Metered() bool {
	cost.Lock()
	defer cost.Unlock()
	if time.Since(cost.asked) > time.Minute {
		cost.asked, cost.pays = time.Now(), metered()
	}
	return cost.pays
}
