package ipgeo

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/lionsoul2014/ip2region/binding/golang/xdb"
)

func TestEmbeddedIPv4(t *testing.T) {
	service := newTestService(t, Options{Enabled: true})
	for _, ip := range []string{"114.114.114.114", "223.5.5.5"} {
		location, ok := service.LookupAddr(netip.MustParseAddr(ip))
		if !ok || location.Kind != KindPublic || location.Country != "中国" ||
			location.Province == "" || location.City == "" || location.ISP == "" {
			t.Errorf("LookupAddr(%q) = %+v, %t", ip, location, ok)
		}
	}
	for ip, wantLabel := range map[string]string{"8.8.8.8": "美国", "1.1.1.1": "澳大利亚"} {
		location, ok := service.LookupAddr(netip.MustParseAddr(ip))
		if !ok || location.Kind != KindPublic || location.Country == "" || location.Label != wantLabel {
			t.Errorf("LookupAddr(%q) = %+v, %t, want label %q", ip, location, ok, wantLabel)
		}
	}
	want, _ := service.LookupAddr(netip.MustParseAddr("114.114.114.114"))
	if canonical, got, ok := service.LookupString("  ::ffff:114.114.114.114  "); !ok ||
		canonical != "114.114.114.114" || got != want {
		t.Errorf("mapped IPv4 lookup = %q, %+v, %t", canonical, got, ok)
	}
}

func TestSpecialAddresses(t *testing.T) {
	service := newTestService(t, Options{})
	for _, test := range []struct {
		ip    string
		kind  Kind
		label string
	}{
		{"127.0.0.1", KindLoopback, "本地回环"},
		{"::1", KindLoopback, "本地回环"},
		{"10.0.0.1", KindPrivate, "内网"},
		{"::ffff:192.168.0.1", KindPrivate, "内网"},
		{"fd00::1", KindPrivate, "内网"},
		{"100.64.0.1", KindPrivate, "内网"},
		{"169.254.1.1", KindReserved, "保留地址"},
		{"fe80::1", KindReserved, "保留地址"},
		{"224.0.0.1", KindReserved, "保留地址"},
		{"ff02::1", KindReserved, "保留地址"},
		{"0.0.0.0", KindReserved, "保留地址"},
		{"::", KindReserved, "保留地址"},
		{"192.0.2.1", KindReserved, "保留地址"},
		{"198.51.100.1", KindReserved, "保留地址"},
		{"203.0.113.1", KindReserved, "保留地址"},
		{"2001:db8::1", KindReserved, "保留地址"},
	} {
		want := Location{Kind: test.kind, Label: test.label}
		canonical, location, ok := service.LookupString(test.ip)
		if !ok || location != want || canonical != netip.MustParseAddr(test.ip).Unmap().String() {
			t.Errorf("LookupString(%q) = %q, %+v, %t", test.ip, canonical, location, ok)
		}
	}
	if canonical, location, ok := service.LookupString("8.8.8.8"); canonical != "8.8.8.8" ||
		ok || location != (Location{}) {
		t.Errorf("disabled public lookup = %q, %+v, %t", canonical, location, ok)
	}
}

func TestLookupRejectsInvalidInput(t *testing.T) {
	service := newTestService(t, Options{Enabled: true})
	for _, input := range []string{
		"", "localhost", "999.1.1.1", "8.8.8.8, 1.1.1.1", "8.8.8.8:443",
		"[2001:4860::8888]:443", "fe80::1%eth0", "::ffff:8.8.8.8%eth0", "8.8.8.8/32",
	} {
		if canonical, location, ok := service.LookupString(input); canonical != "" || location != (Location{}) || ok {
			t.Errorf("LookupString(%q) = %q, %+v, %t", input, canonical, location, ok)
		}
	}
	for _, addr := range []netip.Addr{{}, netip.MustParseAddr("fe80::1%eth0")} {
		if location, ok := service.LookupAddr(addr); location != (Location{}) || ok {
			t.Errorf("LookupAddr(%v) = %+v, %t", addr, location, ok)
		}
	}
}

func TestLookupWithoutIPv6Database(t *testing.T) {
	service := newTestService(t, Options{Enabled: true})
	if canonical, location, ok := service.LookupString("2001:4860::8888"); canonical != "2001:4860::8888" ||
		location != (Location{}) || ok {
		t.Errorf("public IPv6 without database = %q, %+v, %t", canonical, location, ok)
	}
}

func TestExternalIPv4LoadsOnFirstLookup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.xdb")
	service := newTestService(t, Options{Enabled: true, IPv4Path: path})
	service.LookupAddr(netip.MustParseAddr("127.0.0.1"))
	addr := netip.MustParseAddr("8.8.8.8")
	writeTestXDB(t, path, addr, "中国|广东|深圳|电信|CN")
	location, ok := service.LookupAddr(addr)
	if !ok || location.Label != "中国·广东·深圳" || location.ISP != "电信" {
		t.Errorf("external IPv4 lookup = %+v, %t", location, ok)
	}
}

func TestExternalDatabaseVersionMismatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.xdb")
	addr := netip.MustParseAddr("8.8.8.8")
	writeTestXDB(t, path, addr, "中国|广东|深圳|电信|CN")
	if service, err := New(Options{Enabled: true, IPv6Path: path}); err == nil || service != nil {
		t.Fatalf("New with IPv4 in IPv6Path = %v, %v", service, err)
	}

	writeTestXDB(t, path, netip.MustParseAddr("2001:4860::8888"), "中国|广东|深圳|电信|CN")
	service := newTestService(t, Options{Enabled: true, IPv4Path: path})
	if location, ok := service.LookupAddr(addr); location != (Location{}) || ok {
		t.Errorf("IPv4 lookup with incompatible external database = %+v, %t", location, ok)
	}
}

func TestConcurrentLookups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ipv6.xdb")
	ipv6 := netip.MustParseAddr("2001:4860::8888")
	writeTestXDB(t, path, ipv6, "中国|华北|北京|北京|联通|CN")
	service := newTestService(t, Options{Enabled: true, IPv6Path: path})
	ipv4 := netip.MustParseAddr("223.5.5.5")

	var done sync.WaitGroup
	start := make(chan struct{})
	for range 32 {
		done.Add(1)
		go func() {
			defer done.Done()
			<-start
			for range 100 {
				if location, ok := service.LookupAddr(ipv4); !ok || location.Country != "中国" || location.ISP == "" {
					t.Errorf("concurrent IPv4 lookup = %+v, %t", location, ok)
					return
				}
				if location, ok := service.LookupAddr(ipv6); !ok || location.Label != "中国·北京" || location.ISP != "联通" {
					t.Errorf("concurrent IPv6 lookup = %+v, %t", location, ok)
					return
				}
			}
		}()
	}
	close(start)
	done.Wait()

	file := service.ipv6.file
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); !errors.Is(err, os.ErrClosed) {
		t.Errorf("closing the underlying file again = %v, want closed file", err)
	}
	for _, addr := range []netip.Addr{ipv4, ipv6} {
		if location, ok := service.LookupAddr(addr); location != (Location{}) || ok {
			t.Errorf("lookup after Close = %+v, %t", location, ok)
		}
	}
}

func TestParseXDBLocation(t *testing.T) {
	for _, test := range []struct {
		region string
		want   Location
	}{
		{"中国|广东|深圳|电信", Location{"中国", "广东", "深圳", "电信", "中国·广东·深圳", KindPublic}},
		{"中国|华北|北京|北京|联通", Location{"中国", "北京", "北京", "联通", "中国·北京", KindPublic}},
		{" 中国 | 0 | 杭州 |  | CN ", Location{"中国", "", "杭州", "", "中国·杭州", KindPublic}},
		{"中国|华东|江苏|南京|移动|CN", Location{"中国", "江苏", "南京", "移动", "中国·江苏·南京", KindPublic}},
		{"美国|北美|加州|0|Google", Location{"美国", "加州", "", "Google", "美国", KindPublic}},
		{"United States|California|Mountain View|Google LLC|US",
			Location{"United States", "California", "Mountain View", "Google LLC", "美国", KindPublic}},
		{"0|0|0|0|0", Location{}},
		{"invalid", Location{}},
	} {
		if location, ok := parseXDBLocation(test.region); location != test.want || ok != (test.want.Label != "") {
			t.Errorf("parseXDBLocation(%q) = %+v, %t, want %+v", test.region, location, ok, test.want)
		}
	}
}

func newTestService(t *testing.T, options Options) *Service {
	t.Helper()
	dir := t.TempDir()
	if options.IPv4Path == "" {
		options.IPv4Path = filepath.Join(dir, "missing-v4.xdb")
	}
	if options.IPv6Path == "" {
		options.IPv6Path = filepath.Join(dir, "missing-v6.xdb")
	}
	service, err := New(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	return service
}

func writeTestXDB(t *testing.T, path string, addr netip.Addr, region string) {
	t.Helper()
	version := xdb.IPv6
	addressBytes := addr.AsSlice()
	vectorOffset := xdb.HeaderInfoLength + (int(addressBytes[0])*xdb.VectorIndexCols+int(addressBytes[1]))*xdb.VectorIndexSize
	if addr.Is4() {
		version = xdb.IPv4
		slices.Reverse(addressBytes)
	}

	dataOffset := xdb.XdbBufferMinBytes
	segmentOffset := dataOffset + len(region)
	content := make([]byte, segmentOffset+version.SegmentIndexSize)
	binary.LittleEndian.PutUint16(content, xdb.Structure30)
	binary.LittleEndian.PutUint16(content[2:], uint16(xdb.VectorIndexPolicy))
	binary.LittleEndian.PutUint32(content[8:], uint32(segmentOffset))
	binary.LittleEndian.PutUint32(content[12:], uint32(segmentOffset))
	binary.LittleEndian.PutUint16(content[16:], uint16(version.Id))
	binary.LittleEndian.PutUint16(content[18:], 4)
	binary.LittleEndian.PutUint32(content[vectorOffset:], uint32(segmentOffset))
	binary.LittleEndian.PutUint32(content[vectorOffset+4:], uint32(segmentOffset))
	copy(content[dataOffset:], region)

	segment := content[segmentOffset:]
	copy(segment, addressBytes)
	copy(segment[version.Bytes:], addressBytes)
	binary.LittleEndian.PutUint16(segment[version.Bytes*2:], uint16(len(region)))
	binary.LittleEndian.PutUint32(segment[version.Bytes*2+2:], uint32(dataOffset))
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
}
