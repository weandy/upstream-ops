package ipgeo

import (
	"slices"
	"strings"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

func parseXDBLocation(region string) (Location, bool) {
	fields := strings.Split(region, "|")
	var countryCode language.Region
	switch len(fields) {
	case 4:
	case 5:
		// 五段可能是新版的四段加 ISO 代码，也可能包含旧版的区域字段。
		countryCode = isoRegion(fields[4])
		if countryCode.IsCountry() {
			fields = fields[:4]
		}
	case 6:
		countryCode = isoRegion(fields[5])
		fields = fields[:5]
	default:
		return Location{}, false
	}

	provinceIndex := len(fields) - 3
	location := Location{
		Country:  xdbField(fields[0]),
		Province: xdbField(fields[provinceIndex]),
		City:     xdbField(fields[provinceIndex+1]),
		ISP:      xdbField(fields[provinceIndex+2]),
		Kind:     KindPublic,
	}
	if location.Country == "中国" || strings.EqualFold(location.Country, "China") {
		location.Label = regionLabel("中国", location.Province, location.City)
	} else if location.Country == "" {
		location.Label = regionLabel(location.Province, location.City)
	} else {
		location.Label = location.Country
		if countryCode.IsCountry() {
			if name := display.SimplifiedChinese.Regions().Name(countryCode); name != "" {
				location.Label = name
			}
		}
	}
	if location.Label == "" {
		return Location{}, false
	}
	return location, true
}

func regionLabel(fields ...string) string {
	labels := fields[:0]
	for _, field := range fields {
		if field != "" && !slices.Contains(labels, field) {
			labels = append(labels, field)
		}
	}
	return strings.Join(labels, "·")
}

func isoRegion(value string) language.Region {
	value = strings.TrimSpace(value)
	if len(value) != 2 || value[0] < 'A' || value[0] > 'Z' || value[1] < 'A' || value[1] > 'Z' {
		return language.Region{}
	}
	region, _ := language.ParseRegion(value)
	return region
}

func xdbField(value string) string {
	value = strings.TrimSpace(value)
	if value == "0" {
		return ""
	}
	return value
}
