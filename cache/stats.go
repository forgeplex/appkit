package cache

import "sync/atomic"

// counters track cumulative L1 activity for [Cache.Stats]. They live outside the
// entry mutex so Stats can be read without contending on the cache map.
type counters struct {
	hits         atomic.Int64
	misses       atomic.Int64
	invalidation atomic.Int64
}

func (c *counters) addHit()          { c.hits.Add(1) }
func (c *counters) addMiss()         { c.misses.Add(1) }
func (c *counters) addInvalidation() { c.invalidation.Add(1) }
