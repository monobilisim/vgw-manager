package services

import (
	"os/exec"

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
}

// New returns a Service for the configuration.
func New(c *config.Config) *Service {
	return &Service{
		Cfg:   c,
		ZFS:   ZFS{},
		VGW:   NewVersityGWService(c),
		Users: &UserService{Path: c.UsersJSONPath},
	}
}
