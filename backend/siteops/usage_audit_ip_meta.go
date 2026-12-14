package siteops

import (
	"net/netip"

	"github.com/bejix/upstream-ops/backend/ipgeo"
)

type auditIPMetadata struct {
	locator   ipgeo.Locator
	seen      map[netip.Addr]struct{}
	locations map[string]ipgeo.Location
}

func (a *usageAuditCoordinator) ipMetadata() auditIPMetadata {
	a.mu.Lock()
	defer a.mu.Unlock()
	return auditIPMetadata{locator: a.locator}
}

func (m *auditIPMetadata) lookupAddr(addr netip.Addr) (ipgeo.Location, bool) {
	if m == nil || m.locator == nil || !addr.IsValid() {
		return ipgeo.Location{}, false
	}
	if _, exists := m.seen[addr]; exists {
		loc, ok := m.locations[addr.String()]
		return loc, ok
	}
	if m.seen == nil {
		m.seen = make(map[netip.Addr]struct{})
	}
	m.seen[addr] = struct{}{}
	if loc, ok := m.locator.LookupAddr(addr); ok {
		if m.locations == nil {
			m.locations = make(map[string]ipgeo.Location)
		}
		m.locations[addr.String()] = loc
		return loc, true
	}
	return ipgeo.Location{}, false
}

func (m *auditIPMetadata) add(raw string) {
	if m.locator == nil {
		return
	}
	addr, ok := usageAuditIP(raw)
	if !ok {
		return
	}
	m.lookupAddr(addr)
}

func (a *usageAuditCoordinator) ipMeta(items []UsageAuditItem, buckets []UsageAuditIPBucket, clues []UsageAuditClue) map[string]ipgeo.Location {
	meta := a.ipMetadata()
	for _, item := range items {
		meta.add(item.IP)
	}
	for _, bucket := range buckets {
		meta.add(bucket.IP)
	}
	for _, clue := range clues {
		for _, addr := range clue.IPAddresses {
			meta.add(addr)
		}
	}
	return meta.locations
}

func (a *usageAuditCoordinator) anomalyIPMeta(out UsageAuditAnomalyDetailResult, existing *auditIPMetadata) map[string]ipgeo.Location {
	meta := existing
	if meta == nil {
		fresh := a.ipMetadata()
		meta = &fresh
	}
	for _, window := range out.CollisionWindows {
		for _, ip := range window.IPs {
			meta.add(ip.IP)
		}
	}
	for _, ip := range out.SharedIPs {
		meta.add(ip.IP)
	}
	for _, key := range out.KeyBreakdowns {
		for _, ip := range key.TopIPs {
			meta.add(ip.IP)
		}
	}
	for _, ip := range out.TopIPs {
		meta.add(ip.IP)
	}
	for _, sample := range out.EvidenceSamples {
		meta.add(sample.IP)
	}
	return meta.locations
}
