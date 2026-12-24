package services

import (
	"fmt"
	"net"
	"regexp"
	"strings"

	"github.com/monobilisim/vgw-manager/config"
	"github.com/monobilisim/vgw-manager/models"
	"github.com/monobilisim/vgw-manager/size"
)

// checkS3Name applies VersityGW's strict bucket name rule on top of
// validateBucketName: it must end with a letter or digit and must not look like an IP address.
func checkS3Name(name string) error {
	if err := validateBucketName(name); err != nil {
		return err
	}
	if last := name[len(name)-1]; !(last >= 'a' && last <= 'z' || last >= '0' && last <= '9') {
		return fmt.Errorf("%w: bucket name must end with a letter or digit", ErrInvalidInput)
	}
	if net.ParseIP(name) != nil {
		return fmt.Errorf("%w: bucket name must not be an IP address", ErrInvalidInput)
	}
	return nil
}

// CheckName applies the naming limits. With enforce "warn" problems come back as warnings.
func CheckName(l config.NamingLimits, name string) (warnings []string, err error) {
	var problems []string
	if l.Pattern != "" {
		re, err := regexp.Compile(l.Pattern)
		if err != nil {
			return nil, fmt.Errorf("invalid naming.pattern: %w", err)
		}
		if !re.MatchString(name) {
			problems = append(problems, fmt.Sprintf("name %q does not match %s", name, l.Pattern))
		}
	}
	if len(l.Customers) > 0 && CustomerOf(l, name) == "" {
		problems = append(problems, fmt.Sprintf("name %q must start with a customer identifier (%s-...)", name, strings.Join(l.Customers, "-, ")))
	}
	if len(problems) == 0 {
		return nil, nil
	}
	if l.Enforce == "warn" {
		return problems, nil
	}
	return nil, fmt.Errorf("%w: %s", ErrInvalidInput, strings.Join(problems, "; "))
}

// CustomerOf returns the customer identifier the name starts with, or "".
func CustomerOf(l config.NamingLimits, name string) string {
	for _, c := range l.Customers {
		if strings.HasPrefix(name, c+"-") {
			return c
		}
	}
	return ""
}

// ResolveQuota turns user input into a quota in bytes (0 = none), applying
// default, min and max. An empty input uses the default; no quota must be asked for explicitly.
func ResolveQuota(l config.QuotaLimits, input string, unlimited bool) (int64, error) {
	if unlimited {
		if l.Required {
			return 0, fmt.Errorf("%w: a quota is required by limits.quota.required", ErrInvalidInput)
		}
		return 0, nil
	}
	var n int64
	switch {
	case input != "":
		v, err := size.Parse(input)
		if err != nil {
			return 0, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		n = v
	case l.Default > 0:
		n = int64(l.Default)
	default:
		return 0, fmt.Errorf("%w: quota is required (e.g. 2T)", ErrInvalidInput)
	}
	if n <= 0 {
		return 0, fmt.Errorf("%w: quota must be above zero", ErrInvalidInput)
	}
	if l.Min > 0 && n < int64(l.Min) {
		return 0, fmt.Errorf("%w: quota %s is below the minimum %s", ErrInvalidInput, size.Format(n), size.Format(int64(l.Min)))
	}
	if l.Max > 0 && n > int64(l.Max) {
		return 0, fmt.Errorf("%w: quota %s is above the maximum %s", ErrInvalidInput, size.Format(n), size.Format(int64(l.Max)))
	}
	return n, nil
}

// UsagePercent returns used/quota in percent, or -1 when the bucket has no quota.
func UsagePercent(b models.Bucket) int {
	if !b.Dataset || b.QuotaBytes == 0 {
		return -1
	}
	return int(b.UsedBytes * 100 / b.QuotaBytes)
}
