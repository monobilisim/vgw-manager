package services

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/monobilisim/vgw-manager/models"
	"github.com/monobilisim/vgw-manager/size"
)

// ErrInvalidInput marks validation failures so the API layer can answer 400
// instead of 500.
var ErrInvalidInput = errors.New("invalid input")

// ErrBucketNotEmpty is returned when a delete would destroy objects.
var ErrBucketNotEmpty = errors.New("bucket is not empty")

// ErrBucketNotFound means no ZFS dataset exists for the bucket.
var ErrBucketNotFound = errors.New("bucket not found")

// metaTmpDir is VersityGW's posix scratch dir; upstream ignores it when deciding emptiness.
const metaTmpDir = ".sgwtmp"

// datasetPath is the ZFS dataset of a bucket.
func (s *Service) datasetPath(name string) string {
	return s.Cfg.ZFSPoolBase + "/" + name
}

// zfsBytes reads a "zfs -p" number; "-" and "none" are 0.
func zfsBytes(v string) int64 {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func quotaText(b int64) string {
	if b == 0 {
		return "none"
	}
	return size.Format(b)
}

// ListDatasets returns the bucket datasets directly under zfsPoolBase, sorted by name.
func (s *Service) ListDatasets() ([]models.Bucket, error) {
	_, buckets, err := s.ListZFS()
	return buckets, err
}

// ListZFS returns zfsPoolBase itself and the bucket datasets directly under it.
func (s *Service) ListZFS() (pool models.Bucket, buckets []models.Bucket, err error) {
	output, err := s.ZFS.Run("list", "-Hp", "-o", "name,mountpoint,quota,used,avail,mounted", "-t", "filesystem", "-d", "1", s.Cfg.ZFSPoolBase)
	if err != nil {
		return pool, nil, fmt.Errorf("failed to list ZFS filesystems: %w (output: %s)", err, string(output))
	}

	buckets = make([]models.Bucket, 0)
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) < 6 {
			continue
		}
		quota, used, avail := zfsBytes(fields[2]), zfsBytes(fields[3]), zfsBytes(fields[4])
		b := models.Bucket{
			Mountpoint: fields[1],
			Quota:      quotaText(quota),
			Used:       size.Format(used),
			Available:  size.Format(avail),
			QuotaBytes: quota,
			UsedBytes:  used,
			AvailBytes: avail,
			Dataset:    true,
			Mounted:    fields[5] == "yes",
		}
		if fields[0] == s.Cfg.ZFSPoolBase {
			b.Name = fields[0]
			pool = b
			continue
		}
		name, ok := strings.CutPrefix(fields[0], s.Cfg.ZFSPoolBase+"/")
		if !ok || name == "" {
			continue
		}
		b.Name = name
		buckets = append(buckets, b)
	}

	sort.Slice(buckets, func(i, j int) bool {
		return buckets[i].Name < buckets[j].Name
	})
	return pool, buckets, nil
}

// validateBucketName guards every path that interpolates a name into zfs
// arguments or signed URLs: "/" would escape the pool base, "@" names a
// snapshot, and a leading "-" would be parsed as an option.
func validateBucketName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: bucket name is required", ErrInvalidInput)
	}
	if len(name) < 3 || len(name) > 63 {
		return fmt.Errorf("%w: bucket name must be 3-63 characters", ErrInvalidInput)
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '.':
		default:
			return fmt.Errorf("%w: bucket name may only contain lowercase letters, digits, dots, and hyphens", ErrInvalidInput)
		}
	}
	if strings.HasPrefix(name, "-") || strings.HasPrefix(name, ".") ||
		strings.HasSuffix(name, ".") || strings.Contains(name, "..") {
		return fmt.Errorf("%w: bucket name may only contain lowercase letters, digits, dots, and hyphens", ErrInvalidInput)
	}
	return nil
}

// validAccessKey reports whether s is safe to interpolate into bucket
// policy JSON: printable, no quotes or backslashes that could break out of
// the string literal.
func validAccessKey(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			return false
		}
	}
	return true
}

// createDataset creates the bucket's ZFS dataset with a quota in bytes (0 = none).
// Ownership is handled separately via the change-bucket-owner API.
func (s *Service) createDataset(name string, quota int64) error {
	args := []string{"create", "-o", "mountpoint=" + s.Cfg.MountBase + "/" + name}
	if quota > 0 {
		args = append(args, "-o", fmt.Sprintf("quota=%d", quota))
	}
	args = append(args, "--", s.datasetPath(name))
	if output, err := s.zfs(args...); err != nil {
		return fmt.Errorf("failed to create ZFS bucket: %w (output: %s)", err, string(output))
	}
	return nil
}

// destroyDataset destroys an empty, mounted ZFS bucket. Without -r, zfs refuses
// datasets that still have snapshots or children.
func (s *Service) destroyDataset(name string) error {
	zfsPath := s.datasetPath(name)
	bucket, err := s.GetDataset(name)
	if err != nil {
		return err
	}
	out, err := s.ZFS.Run("get", "-H", "-o", "value", "mounted", "--", zfsPath)
	if err != nil {
		return fmt.Errorf("failed to read ZFS mount state: %w (output: %s)", err, string(out))
	}
	// An unmounted dataset shows an empty directory even when it holds data.
	if strings.TrimSpace(string(out)) != "yes" {
		return fmt.Errorf("refusing to delete %s: dataset is not mounted", zfsPath)
	}
	if err := checkBucketDirEmpty(s.ListDir, bucket.Mountpoint); err != nil {
		return err
	}
	if output, err := s.zfs("destroy", "--", zfsPath); err != nil {
		return fmt.Errorf("failed to delete ZFS bucket: %w (output: %s)", err, string(output))
	}
	return nil
}

func listDir(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names, err
}

func checkBucketDirEmpty(list func(string) ([]string, error), dir string) error {
	names, err := list(dir)
	if err != nil {
		return fmt.Errorf("failed to inspect bucket directory: %w", err)
	}
	for _, n := range names {
		if n != metaTmpDir {
			return fmt.Errorf("%w: %s contains %q", ErrBucketNotEmpty, dir, n)
		}
	}
	return nil
}

// GetDataset returns the dataset of a bucket or ErrBucketNotFound.
func (s *Service) GetDataset(name string) (*models.Bucket, error) {
	buckets, err := s.ListDatasets()
	if err != nil {
		return nil, err
	}
	for _, bucket := range buckets {
		if bucket.Name == name {
			return &bucket, nil
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrBucketNotFound, name)
}

// QuotaChange is the result of SetQuota. Quotas are in bytes, 0 = none.
type QuotaChange struct {
	Bucket string `json:"bucket"`
	Old    int64  `json:"oldQuotaBytes"`
	New    int64  `json:"quotaBytes"`
	Used   int64  `json:"usedBytes"`
}

// SetQuota changes a bucket's ZFS quota within the limits (zfs set quota=<bytes>).
// A quota below the space already used is refused.
// An empty input uses limits.quota.default; unlimited removes the quota if the limits allow it.
func (s *Service) SetQuota(name, input string, unlimited bool) (QuotaChange, error) {
	c := QuotaChange{Bucket: name}
	if err := validateBucketName(name); err != nil {
		return c, err
	}
	quota, err := ResolveQuota(s.Cfg.Limits.Quota, input, unlimited)
	if err != nil {
		return c, err
	}
	b, err := s.GetDataset(name)
	if err != nil {
		return c, err
	}
	c.Old, c.New, c.Used = b.QuotaBytes, quota, b.UsedBytes
	if quota > 0 && quota < b.UsedBytes {
		return c, fmt.Errorf("%w: quota %s is below the used space %s of %s; writes would stop", ErrInvalidInput, size.Short(quota), size.Short(b.UsedBytes), name)
	}
	value := "none"
	if quota > 0 {
		value = strconv.FormatInt(quota, 10)
	}
	if out, err := s.zfs("set", "quota="+value, "--", s.datasetPath(name)); err != nil {
		return c, fmt.Errorf("failed to set quota: %w (output: %s)", err, string(out))
	}
	return c, nil
}
