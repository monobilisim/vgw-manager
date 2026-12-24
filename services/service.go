package services

import (
	"os/exec"
	"strings"

	"github.com/monobilisim/vgw-manager/config"
)

// Runner runs a zfs command and returns its combined output.
type Runner interface {
	Run(args ...string) ([]byte, error)
}

// ZFS runs the real zfs binary.
type ZFS struct{}

func (ZFS) Run(args ...string) ([]byte, error) {
	return exec.Command("zfs", args...).CombinedOutput()
}

// Service combines ZFS datasets, the VersityGW API and users.json.
// CLI, API and TUI call it so they apply the same rules.
type Service struct {
	Cfg   *config.Config
	ZFS   Runner
	VGW   *VersityGWService
	Users *UserService
	// ListDir lists the entries of a bucket directory (the emptiness check before a delete).
	ListDir func(dir string) ([]string, error)

	// plan collects the changes a dry run would make; nil runs them.
	plan *[]string
}

// DryRun returns a copy of the Service that runs every check and read but
// records changes instead of making them. Planned lists them.
func (s *Service) DryRun() *Service {
	c := *s
	c.plan = &[]string{}
	return &c
}

// Planned returns the changes recorded by a dry run.
func (s *Service) Planned() []string {
	if s.plan == nil {
		return nil
	}
	return *s.plan
}

// IsDryRun reports whether changes are only recorded.
func (s *Service) IsDryRun() bool { return s.plan != nil }

// do runs a change, or records it in a dry run.
func (s *Service) do(action string, change func() error) error {
	if s.plan != nil {
		*s.plan = append(*s.plan, action)
		return nil
	}
	return change()
}

// zfs runs a zfs command that changes state.
func (s *Service) zfs(args ...string) ([]byte, error) {
	var out []byte
	err := s.do("zfs "+strings.Join(args, " "), func() error {
		var err error
		out, err = s.ZFS.Run(args...)
		return err
	})
	return out, err
}

// New returns a Service for the configuration.
func New(c *config.Config) *Service {
	return &Service{
		Cfg:     c,
		ZFS:     ZFS{},
		VGW:     NewVersityGWService(c),
		Users:   &UserService{Path: c.UsersJSONPath},
		ListDir: listDir,
	}
}
