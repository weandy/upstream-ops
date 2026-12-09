package ipgeo

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"math"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/lionsoul2014/ip2region/binding/golang/xdb"
)

const (
	defaultIPv4Path = "./data/geoip/ip2region_v4.xdb"
	defaultIPv6Path = "./data/geoip/ip2region_v6.xdb"
)

//go:embed data/ip2region_v4.xdb.gz
var embeddedIPv4 []byte

var carrierNAT = netip.MustParsePrefix("100.64.0.0/10")

var documentationNetworks = [...]netip.Prefix{
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("2001:db8::/32"),
}

// Options 配置外部 xdb 路径。空路径使用默认位置。
type Options struct {
	Enabled  bool
	IPv4Path string
	IPv6Path string
}

// Service 提供并发安全的离线 IP 归属地查询。
type Service struct {
	enabled  bool
	closed   atomic.Bool
	ipv4Path string
	ipv4Once sync.Once
	ipv4     atomic.Pointer[xdb.Searcher]
	ipv6     *ipv6Database
}

var _ Locator = (*Service)(nil)

// New 创建查询服务。IPv4 数据在首次公网 IPv4 查询时加载。
func New(cfg Options) (*Service, error) {
	service := &Service{enabled: cfg.Enabled}
	if !cfg.Enabled {
		return service, nil
	}
	if cfg.IPv4Path == "" {
		cfg.IPv4Path = defaultIPv4Path
	}
	if cfg.IPv6Path == "" {
		cfg.IPv6Path = defaultIPv6Path
	}

	ipv6, err := openIPv6(cfg.IPv6Path)
	if err != nil {
		return nil, fmt.Errorf("open IPv6 xdb: %w", err)
	}
	service.ipv4Path = cfg.IPv4Path
	service.ipv6 = ipv6
	return service, nil
}

// Close 停止查询并释放数据库资源。可并发调用或重复调用。
func (s *Service) Close() error {
	s.closed.Store(true)
	s.ipv4Once.Do(func() {}) // 等待正在加载的数据，或阻止后续加载。
	s.ipv4.Store(nil)
	if s.ipv6 != nil {
		return s.ipv6.close()
	}
	return nil
}

// LookupString 返回有效地址的规范形式。有归属地或特殊地址分类时 ok 为真。
func (s *Service) LookupString(raw string) (string, Location, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil || addr.Zone() != "" {
		return "", Location{}, false
	}
	addr = addr.Unmap()
	location, ok := s.LookupAddr(addr)
	return addr.String(), location, ok
}

// LookupAddr 查询无 zone 的地址，先识别特殊地址，再读取本地数据库。
func (s *Service) LookupAddr(addr netip.Addr) (Location, bool) {
	if !addr.IsValid() || addr.Zone() != "" || s.closed.Load() {
		return Location{}, false
	}
	addr = addr.Unmap()
	if location, ok := specialLocation(addr); ok {
		return location, true
	}
	if !s.enabled {
		return Location{}, false
	}

	var region string
	var err error
	if addr.Is4() {
		s.ipv4Once.Do(func() {
			s.ipv4.Store(loadIPv4(s.ipv4Path))
		})
		if searcher := s.ipv4.Load(); searcher != nil {
			// 绑定在查询时会重置 I/O 计数。每次复制搜索状态，共享只读内容。
			query := *searcher
			region, err = query.Search(addr.AsSlice())
		}
	} else if s.ipv6 != nil {
		region, err = s.ipv6.search(addr)
	}
	if err != nil {
		return Location{}, false
	}
	return parseXDBLocation(region)
}

func specialLocation(addr netip.Addr) (Location, bool) {
	switch {
	case addr.IsLoopback():
		return Location{Kind: KindLoopback, Label: "本地回环"}, true
	case addr.IsPrivate() || carrierNAT.Contains(addr):
		return Location{Kind: KindPrivate, Label: "内网"}, true
	case addr.IsLinkLocalUnicast(), addr.IsMulticast(), addr.IsUnspecified():
		return Location{Kind: KindReserved, Label: "保留地址"}, true
	}
	for _, network := range documentationNetworks {
		if network.Contains(addr) {
			return Location{Kind: KindReserved, Label: "保留地址"}, true
		}
	}
	return Location{}, false
}

func loadIPv4(path string) *xdb.Searcher {
	content, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		reader, gzipErr := gzip.NewReader(bytes.NewReader(embeddedIPv4))
		if gzipErr != nil {
			return nil
		}
		defer reader.Close()
		content, err = io.ReadAll(reader)
	}
	if err != nil {
		return nil
	}

	header, err := xdb.LoadHeaderFromBuff(content)
	if err != nil || validateHeader(header, int64(len(content)), xdb.IPv4) != nil {
		return nil
	}
	searcher, err := xdb.NewWithBuffer(xdb.IPv4, content)
	if err != nil {
		return nil
	}
	return searcher
}

type ipv6Database struct {
	mu     sync.RWMutex
	file   *os.File
	size   int64
	vector []byte
	pool   sync.Pool
}

func openIPv6(path string) (db *ipv6Database, err error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = file.Close()
		}
	}()

	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	header, err := xdb.LoadHeader(file)
	if err != nil {
		return nil, err
	}
	if err := validateHeader(header, info.Size(), xdb.IPv6); err != nil {
		return nil, err
	}
	vector, err := xdb.LoadVectorIndex(file)
	if err != nil {
		return nil, err
	}
	return &ipv6Database{file: file, size: info.Size(), vector: vector}, nil
}

// 每个搜索器持有独立的文件游标，底层文件由 ipv6Database 统一关闭。
type xdbReader struct{ *io.SectionReader }

func (xdbReader) Close() error { return nil }

func (db *ipv6Database) search(addr netip.Addr) (string, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()
	if db.file == nil {
		return "", nil
	}

	searcher, _ := db.pool.Get().(*xdb.Searcher)
	if searcher == nil {
		reader := xdbReader{io.NewSectionReader(db.file, 0, db.size)}
		var err error
		searcher, err = xdb.NewWithReader(xdb.IPv6, reader, db.vector, nil)
		if err != nil {
			return "", err
		}
	}
	defer db.pool.Put(searcher)
	return searcher.Search(addr.AsSlice())
}

func (db *ipv6Database) close() error {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.file == nil {
		return nil
	}
	err := db.file.Close()
	db.file = nil
	db.vector = nil
	db.pool = sync.Pool{}
	return err
}

func validateHeader(header *xdb.Header, size int64, want *xdb.Version) error {
	version, err := xdb.VersionFromHeader(header)
	if err != nil {
		return err
	}
	if version.Id != want.Id {
		return fmt.Errorf("xdb version %s, expected %s", version.Name, want.Name)
	}
	if header.IndexPolicy != xdb.VectorIndexPolicy ||
		(header.Version == xdb.Structure30 && header.RuntimePtrBytes != 4) {
		return errors.New("unsupported xdb index format")
	}
	if size <= xdb.XdbBufferMinBytes || size > math.MaxUint32 ||
		header.StartIndexPtr < xdb.XdbBufferMinBytes || header.EndIndexPtr < header.StartIndexPtr ||
		int64(header.EndIndexPtr)+int64(want.SegmentIndexSize) > size {
		return errors.New("invalid xdb index bounds")
	}
	return nil
}
