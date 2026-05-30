package buddy

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

func ParseBytes(value string) (int64, error) {
	s := strings.TrimSpace(value)
	if s == "" {
		return 0, fmt.Errorf("empty size")
	}
	if strings.EqualFold(s, "unlimited") {
		return -1, nil
	}

	fields := strings.Fields(s)
	var number, suffix string
	if len(fields) == 1 {
		number, suffix = splitNumberSuffix(fields[0])
	} else if len(fields) == 2 {
		number, suffix = fields[0], fields[1]
	} else {
		return 0, fmt.Errorf("invalid size %q", value)
	}
	if number == "" {
		return 0, fmt.Errorf("invalid size %q", value)
	}

	n, err := strconv.ParseFloat(number, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid size %q", value)
	}

	multiplier, ok := sizeSuffixes[strings.ToLower(suffix)]
	if !ok {
		return 0, fmt.Errorf("unknown size suffix %q", suffix)
	}
	bytes := n * float64(multiplier)
	if bytes > math.MaxInt64 {
		return 0, fmt.Errorf("size %q is too large", value)
	}
	return int64(bytes), nil
}

func splitNumberSuffix(s string) (string, string) {
	for i, r := range s {
		if (r < '0' || r > '9') && r != '.' {
			return s[:i], s[i:]
		}
	}
	return s, ""
}

var sizeSuffixes = map[string]int64{
	"":    1,
	"b":   1,
	"k":   1000,
	"kb":  1000,
	"m":   1000 * 1000,
	"mb":  1000 * 1000,
	"g":   1000 * 1000 * 1000,
	"gb":  1000 * 1000 * 1000,
	"t":   1000 * 1000 * 1000 * 1000,
	"tb":  1000 * 1000 * 1000 * 1000,
	"ki":  1024,
	"kib": 1024,
	"mi":  1024 * 1024,
	"mib": 1024 * 1024,
	"gi":  1024 * 1024 * 1024,
	"gib": 1024 * 1024 * 1024,
	"ti":  1024 * 1024 * 1024 * 1024,
	"tib": 1024 * 1024 * 1024 * 1024,
}
