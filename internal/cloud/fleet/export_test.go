package fleet

// InflightWaiters reports how many ProbeAll callers are waiting on the current
// in-flight probe (0 when none), so tests can synchronize on singleflight joins.
func (p *Prober) InflightWaiters() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inflight == nil {
		return 0
	}
	return p.inflight.waiters
}
