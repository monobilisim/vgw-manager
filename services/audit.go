package services

import (
	"fmt"
	"slices"
	"strings"

	"github.com/monobilisim/vgw-manager/size"
)

type Severity int

const (
	Info Severity = iota
	Warn
	Crit
)

func (s Severity) String() string { return [...]string{"info", "warn", "crit"}[s] }

func (s Severity) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

type Finding struct {
	Severity Severity `json:"severity"`
	Kind     string   `json:"kind"`
	Target   string   `json:"target"`
	Message  string   `json:"message"`
}

// Audit checks buckets, users and the pool against the limits. It only reads.
// Findings are sorted by severity, most severe first.
func (s *Service) Audit() ([]Finding, error) {
	var out []Finding
	add := func(sev Severity, kind, target, format string, a ...any) {
		out = append(out, Finding{sev, kind, target, fmt.Sprintf(format, a...)})
	}
	l := s.Cfg.Limits

	pool, datasets, err := s.ListZFS()
	if err != nil {
		return nil, err
	}
	owners, err := s.VGW.ListBucketOwners()
	if err != nil {
		return nil, err
	}
	buckets, err := s.mergeBuckets(datasets, owners)
	if err != nil {
		return nil, err
	}
	users, err := s.Users.ListUsers()
	if err != nil {
		return nil, err
	}

	inGateway := map[string]bool{}
	for _, o := range owners {
		inGateway[o.Name] = true
	}
	userExists := map[string]bool{}
	for _, u := range users {
		userExists[u.Access] = true
	}
	owned := map[string]int{}
	policyAccess := map[string][]string{}
	var quotaSum int64

	for _, b := range buckets {
		for _, u := range b.PolicyUsers {
			if u != b.Owner {
				policyAccess[u] = append(policyAccess[u], b.Name)
			}
		}
		if !b.Dataset {
			add(Crit, "bucket", b.Name, "no ZFS dataset, no quota can be set (created through S3 by an admin or userplus account?)")
		} else {
			quotaSum += b.QuotaBytes
			pct := UsagePercent(b)
			switch {
			case pct < 0:
				add(Crit, "bucket", b.Name, "no quota (%s used)", size.Format(b.UsedBytes))
			case pct >= l.Warnings.UsageCritPercent:
				add(Crit, "bucket", b.Name, "%d%% of quota used", pct)
			case pct >= l.Warnings.UsageWarnPercent:
				add(Warn, "bucket", b.Name, "%d%% of quota used", pct)
			}
			if l.Quota.Max > 0 && b.QuotaBytes > int64(l.Quota.Max) {
				add(Warn, "bucket", b.Name, "quota %s is above the maximum %s", size.Format(b.QuotaBytes), size.Format(int64(l.Quota.Max)))
			}
			if b.QuotaBytes > 0 && b.QuotaBytes < int64(l.Quota.Min) {
				add(Warn, "bucket", b.Name, "quota %s is below the minimum %s", size.Format(b.QuotaBytes), size.Format(int64(l.Quota.Min)))
			}
			if !b.Mounted {
				add(Warn, "bucket", b.Name, "dataset is not mounted")
			}
			if !inGateway[b.Name] {
				add(Warn, "bucket", b.Name, "dataset is not listed by the gateway (invalid bucket name or excluded directory)")
				continue
			}
		}

		switch {
		case b.Owner == "":
			add(Warn, "bucket", b.Name, "no owner")
		case b.Owner == s.Cfg.AdminAccess:
			add(Info, "bucket", b.Name, "owned by the admin account")
		case !userExists[b.Owner]:
			add(Warn, "bucket", b.Name, "owner %s does not exist", b.Owner)
		default:
			owned[b.Owner]++
		}

		if warns, err := CheckName(l.Naming, b.Name); err != nil {
			add(Warn, "bucket", b.Name, "%s", strings.TrimPrefix(err.Error(), ErrInvalidInput.Error()+": "))
		} else {
			for _, m := range warns {
				add(Warn, "bucket", b.Name, "%s", m)
			}
		}

		if b.Public {
			access, err := s.BucketAccess(b.Name)
			if err != nil {
				return nil, err
			}
			var via []string
			if access.PolicyPublic {
				via = append(via, "policy allows everyone")
			}
			for _, g := range access.ACLPublicGrants {
				via = append(via, "ACL grants "+g.Permission+" to all users")
			}
			add(Info, "bucket", b.Name, "public: %s", strings.Join(via, ", "))
		}
	}

	for _, u := range users {
		switch u.Role {
		case "admin", "userplus":
			add(Info, "user", u.Access, "role %s can create buckets through S3, without a dataset or quota", u.Role)
		}
		if u.Role == "admin" || owned[u.Access] > 0 {
			continue
		}
		if names := policyAccess[u.Access]; len(names) > 0 {
			add(Info, "user", u.Access, "owns no bucket, policy gives access to %s", strings.Join(names, ", "))
		} else {
			add(Warn, "user", u.Access, "owns no bucket")
		}
	}

	if total := pool.UsedBytes + pool.AvailBytes; total > 0 {
		if free := int(pool.AvailBytes * 100 / total); free < l.Warnings.PoolFreePercent {
			add(Warn, "pool", pool.Name, "%d%% free (%s)", free, size.Format(pool.AvailBytes))
		}
		if quotaSum > total {
			add(Info, "pool", pool.Name, "bucket quotas add up to %s, more than the pool's %s", size.Format(quotaSum), size.Format(total))
		}
	}

	slices.SortStableFunc(out, func(a, b Finding) int { return int(b.Severity) - int(a.Severity) })
	return out, nil
}

// ExitCode maps findings to 0 (clean or info), 1 (warn) or 2 (crit).
func ExitCode(f []Finding) int {
	code := 0
	for _, x := range f {
		code = max(code, int(x.Severity))
	}
	return code
}
