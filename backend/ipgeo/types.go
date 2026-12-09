package ipgeo

import "net/netip"

// Kind 描述 IP 地址的网络类别。
type Kind string

const (
	KindPublic   Kind = "public"
	KindPrivate  Kind = "private"
	KindLoopback Kind = "loopback"
	KindReserved Kind = "reserved"
)

// Location 描述单个 IP 地址的地区与运营商归属信息。
type Location struct {
	Country  string `json:"country,omitempty"`
	Province string `json:"province,omitempty"`
	City     string `json:"city,omitempty"`
	ISP      string `json:"isp,omitempty"`
	Label    string `json:"label"`
	Kind     Kind   `json:"kind,omitempty"`
}

// Locator 定义只读、并发安全的离线 IP 归属地查询接口。
type Locator interface {
	LookupAddr(addr netip.Addr) (Location, bool)
	LookupString(raw string) (canonicalIP string, loc Location, ok bool)
}

// NopLocator 是空实现，便于未启用 GeoIP 或单测场景安全降级。
type NopLocator struct{}

func (NopLocator) LookupAddr(netip.Addr) (Location, bool)          { return Location{}, false }
func (NopLocator) LookupString(string) (string, Location, bool)    { return "", Location{}, false }
