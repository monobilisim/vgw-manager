package services

import "github.com/monobilisim/vgw-manager/config"

var cfg = config.Default()

// Configure sets the configuration the services use.
func Configure(c *config.Config) { cfg = c }
