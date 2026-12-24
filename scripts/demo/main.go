// Command demo opens the vgw-manager TUI on a made-up VersityGW and zfs pool.
// Nothing real is touched: the gateway is an in-process fake, zfs and the bucket
// directories are simulated, users.json and the config live in a temp directory.
//
//	go run ./scripts/demo              # fake gateway answers after 300ms
//	go run ./scripts/demo -dry-run     # the same with --dry-run
//	go run ./scripts/demo -down        # gateway unreachable
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/monobilisim/vgw-manager/internal/fake"
	"github.com/monobilisim/vgw-manager/ui"
)

func main() {
	dryRun := flag.Bool("dry-run", false, "start the TUI as vgw-manager --dry-run would")
	down := flag.Bool("down", false, "make the fake gateway unreachable")
	latency := flag.Duration("latency", 300*time.Millisecond, "delay of every fake gateway request")
	flag.Parse()
	if err := run(*dryRun, *down, *latency); err != nil {
		fmt.Fprintln(os.Stderr, "demo:", err)
		os.Exit(1)
	}
}

func run(dryRun, down bool, latency time.Duration) error {
	dir, err := os.MkdirTemp("", "vgw-manager-demo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	w := fake.Demo(dir)
	w.Latency, w.Down = latency, down
	svc, stop, err := w.Service(dir)
	if err != nil {
		return err
	}
	defer stop()
	if dryRun {
		svc = svc.DryRun()
	}
	return ui.Run(svc)
}
